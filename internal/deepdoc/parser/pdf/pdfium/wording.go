//go:build cgo

package pdfium

/*
#include <stdint.h>

typedef struct FPDF_DOCUMENT__   { int unused; } *FPDF_DOCUMENT;
typedef struct FPDF_PAGE__       { int unused; } *FPDF_PAGE;
typedef struct FPDF_TEXTPAGE__   { int unused; } *FPDF_TEXTPAGE;
typedef struct FPDF_PAGEOBJECT__ { int unused; } *FPDF_PAGEOBJECT;

typedef struct FS_MATRIX_ {
    float a;
    float b;
    float c;
    float d;
    float e;
    float f;
} FS_MATRIX;

typedef struct FS_RECTF_ {
    float left;
    float top;
    float right;
    float bottom;
} FS_RECTF;

extern unsigned long   FPDF_GetDocPermissions(FPDF_DOCUMENT document);
extern FPDF_PAGE       FPDF_LoadPage(FPDF_DOCUMENT document, int page_index);
extern void            FPDF_ClosePage(FPDF_PAGE page);
extern int             FPDFPage_CountObjects(FPDF_PAGE page);
extern FPDF_PAGEOBJECT FPDFPage_GetObject(FPDF_PAGE page, int index);
extern int             FPDFPageObj_GetType(FPDF_PAGEOBJECT page_object);
extern int             FPDFPageObj_GetBounds(FPDF_PAGEOBJECT page_object,
                                             float* left, float* bottom,
                                             float* right, float* top);

extern FPDF_TEXTPAGE FPDFText_LoadPage(FPDF_PAGE page);
extern void          FPDFText_ClosePage(FPDF_TEXTPAGE text_page);
extern int           FPDFText_CountChars(FPDF_TEXTPAGE text_page);
extern unsigned int  FPDFText_GetUnicode(FPDF_TEXTPAGE text_page, int index);
extern FPDF_PAGEOBJECT FPDFText_GetTextObject(FPDF_TEXTPAGE text_page, int index);
extern int           FPDFText_IsGenerated(FPDF_TEXTPAGE text_page, int index);
extern int           FPDFText_GetLooseCharBox(FPDF_TEXTPAGE text_page, int index, FS_RECTF* rect);
extern int           FPDFText_GetCharOrigin(FPDF_TEXTPAGE text_page, int index,
                                            double* x, double* y);
extern double        FPDFText_GetFontSize(FPDF_TEXTPAGE text_page, int index);
extern int           FPDFText_GetMatrix(FPDF_TEXTPAGE text_page, int index, FS_MATRIX* matrix);
extern unsigned long FPDFText_GetFontInfo(FPDF_TEXTPAGE text_page, int index,
                                          void* buffer, unsigned long buflen,
                                          int* flags);
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unsafe"

	pdfsync "ragflow/internal/deepdoc/parser/pdf/pdfsync"
)

// permitCopy is bit 5 of the PDF permission flags: the reader may copy text.
const permitCopy = 1 << 4

// Flags of a font descriptor in the PDF specification.
const fontForceBold = 1 << 18

// TextRun is a piece of text on one line in one font, in display space. Top is
// the ascender line and Bottom the descender line.
type TextRun struct {
	X0, X1      float64
	Top, Bottom float64
	Text        string
	FontName    string
	FontSize    float64 // as painted, with the scale of the text matrix
	Bold        bool
}

// PageRuns is the text of one page in the order in which the file paints it.
type PageRuns struct {
	Width, Height float64
	Runs          []TextRun
	Images        [][4]float64 // left, top, right, bottom
}

// AllowsCopy tells if the author of the document permits the extraction of its
// text. A document without a restriction has all permission bits set.
func (d *Document) AllowsCopy() (bool, error) {
	var allowed bool
	var err error
	pdfsync.With(func() {
		if d.handle == nil {
			err = errors.New("pdfium: document is closed")
			return
		}
		allowed = uint64(C.FPDF_GetDocPermissions(d.handle))&permitCopy != 0
	})
	return allowed, err
}

// ExtractRuns reads the horizontal text of a zero-based page and the boxes of
// its pictures.
//
// ExtractChars returns the characters in the order of x, which is enough for a
// layout model. Rules that look for headings and columns also need the order of
// painting, the weight of the font and the real letter size.
func (d *Document) ExtractRuns(pageNum int) (PageRuns, error) {
	var out PageRuns
	var err error
	pdfsync.With(func() {
		if d.handle == nil {
			err = errors.New("pdfium: document is closed")
			return
		}
		page := C.FPDF_LoadPage(d.handle, C.int(pageNum))
		if page == nil {
			err = fmt.Errorf("pdfium: FPDF_LoadPage(%d) returned nil", pageNum)
			return
		}
		defer C.FPDF_ClosePage(page)
		xf := readDisplayTransform(page)
		out.Width, out.Height = xf.width, xf.height
		out.Images = imageBoxesLocked(page, xf)
		out.Runs, err = textRunsLocked(page, xf)
	})
	return out, err
}

func imageBoxesLocked(page C.FPDF_PAGE, xf displayTransform) [][4]float64 {
	const image = 3
	var boxes [][4]float64
	for i := 0; i < int(C.FPDFPage_CountObjects(page)); i++ {
		object := C.FPDFPage_GetObject(page, C.int(i))
		if object == nil || C.FPDFPageObj_GetType(object) != image {
			continue
		}
		var left, bottom, right, top C.float
		if C.FPDFPageObj_GetBounds(object, &left, &bottom, &right, &top) == 0 {
			continue
		}
		x0, y0, x1, y1 := xf.rect(float64(left), float64(bottom), float64(right), float64(top))
		boxes = append(boxes, [4]float64{x0, y0, x1, y1})
	}
	return boxes
}

// runGlyph is one character with its place on the baseline.
type runGlyph struct {
	r        rune
	x0, x1   float64
	baseline float64
	size     float64
	font     string
	bold     bool
	object   C.FPDF_PAGEOBJECT // the text object that paints it
}

func textRunsLocked(page C.FPDF_PAGE, xf displayTransform) ([]TextRun, error) {
	textPage := C.FPDFText_LoadPage(page)
	if textPage == nil {
		return nil, errors.New("pdfium: FPDFText_LoadPage returned nil")
	}
	defer C.FPDFText_ClosePage(textPage)
	count := int(C.FPDFText_CountChars(textPage))
	if count < 0 {
		return nil, fmt.Errorf("pdfium: FPDFText_CountChars returned %d", count)
	}
	builder := runBuilder{painted: make(map[paintedKey]runGlyph, count)}
	for i := 0; i < count; i++ {
		// PDFium adds spaces and line breaks that the file does not have. The gaps
		// show the breaks.
		if C.FPDFText_IsGenerated(textPage, C.int(i)) == 1 {
			if C.FPDFText_GetUnicode(textPage, C.int(i)) == ' ' {
				builder.space()
			}
			continue
		}
		if glyph, ok := readRunGlyph(textPage, i, xf); ok {
			builder.add(glyph)
		}
	}
	builder.flush()
	return builder.runs, nil
}

func readRunGlyph(textPage C.FPDF_TEXTPAGE, i int, xf displayTransform) (runGlyph, bool) {
	var g runGlyph
	code := uint32(C.FPDFText_GetUnicode(textPage, C.int(i)))
	switch code {
	case 0:
		return g, false
	case 2, 0xFFFE:
		// PDFium replaces the hyphen of a divided word at the end of a line.
		code = '-'
	}
	g.r = rune(code)
	if unicode.IsSpace(g.r) {
		g.r = ' '
	} else if unicode.IsControl(g.r) {
		return g, false
	}
	var matrix C.FS_MATRIX
	scale := 1.0
	if C.FPDFText_GetMatrix(textPage, C.int(i), &matrix) != 0 {
		// The direction of the text on the page as it is shown.
		x0, y0 := xf.point(0, 0).X, xf.point(0, 0).Y
		along := xf.point(float64(matrix.a), float64(matrix.b))
		dx, dy := along.X-x0, along.Y-y0
		if dx <= 0 || math.Abs(dy) > 0.2*dx {
			return g, false
		}
		scale = math.Hypot(float64(matrix.c), float64(matrix.d))
	}
	var rect C.FS_RECTF
	var ox, oy C.double
	if C.FPDFText_GetLooseCharBox(textPage, C.int(i), &rect) == 0 ||
		C.FPDFText_GetCharOrigin(textPage, C.int(i), &ox, &oy) == 0 {
		return g, false
	}
	x0, _, x1, _ := xf.rect(float64(rect.left), float64(rect.bottom), float64(rect.right), float64(rect.top))
	g.x0, g.x1 = x0, x1
	g.baseline = xf.point(float64(ox), float64(oy)).Y
	g.size = float64(C.FPDFText_GetFontSize(textPage, C.int(i))) * scale
	g.font, g.bold = runFont(textPage, i)
	g.object = C.FPDFText_GetTextObject(textPage, C.int(i))
	return g, g.size > 0
}

func runFont(textPage C.FPDF_TEXTPAGE, i int) (string, bool) {
	var flags C.int
	buf := make([]byte, 256)
	n := int(C.FPDFText_GetFontInfo(textPage, C.int(i), unsafe.Pointer(&buf[0]), C.ulong(len(buf)), &flags))
	if n <= 1 || n > len(buf) {
		return "", false
	}
	name := string(buf[:n-1])
	lower := strings.ToLower(name)
	bold := int(flags)&fontForceBold != 0 || strings.Contains(lower, "bold") ||
		strings.Contains(lower, "black") || strings.Contains(lower, "heavy")
	return name, bold
}

// paintedKey is a square of the page, with a character that is in it.
type paintedKey struct {
	r    rune
	x, y int
}

type runBuilder struct {
	runs    []TextRun
	current []runGlyph
	painted map[paintedKey]runGlyph
}

// paintedBefore tells if the same character is already at this place. Some files
// paint a text twice to make it look bold.
func (b *runBuilder) paintedBefore(g runGlyph) bool {
	const square = 4.0
	x, y := int(math.Floor(g.x0/square)), int(math.Floor(g.baseline/square))
	for dx := -1; dx <= 1; dx++ {
		for dy := -1; dy <= 1; dy++ {
			other, exists := b.painted[paintedKey{g.r, x + dx, y + dy}]
			if exists && math.Abs(other.x0-g.x0) < 0.1*g.size && math.Abs(other.baseline-g.baseline) < 0.1*g.size {
				return true
			}
		}
	}
	b.painted[paintedKey{g.r, x, y}] = g
	return false
}

// space adds a space of no width.
func (b *runBuilder) space() {
	if n := len(b.current); n > 0 && b.current[n-1].r != ' ' {
		last := b.current[n-1]
		last.r, last.x0 = ' ', last.x1
		b.current = append(b.current, last)
	}
}

// widestGap returns the widest gap in a run before the next glyph, in letter
// heights. A wider gap divides two columns or two table cells.
func (b *runBuilder) widestGap(next runGlyph) float64 {
	n := len(b.current)
	if n == 0 {
		return 0
	}
	if b.current[n-1].object == next.object {
		return 3.5 // justified text can have very wide spaces
	}
	if !slices.ContainsFunc(b.current, func(g runGlyph) bool { return unicode.IsLetter(g.r) }) {
		return 1.2 // a clause number or a bullet, and its text
	}
	return 0.6
}

func (b *runBuilder) add(g runGlyph) {
	limit := b.widestGap(g) * g.size
	var last *runGlyph
	if len(b.current) > 0 {
		last = &b.current[len(b.current)-1]
	}
	// The letters of a ligature (fi, ff) have one place.
	ligature := last != nil && last.x0 == g.x0 && last.x1 == g.x1 && last.baseline == g.baseline
	if g.r != ' ' && !ligature && b.paintedBefore(g) {
		return
	}
	if last != nil && !ligature {
		gap := g.x0 - last.x1
		// A space can have another font than the words beside it.
		same := g.r == ' ' || (last.font == g.font && math.Abs(last.size-g.size) < 0.05*g.size)
		if !same || math.Abs(last.baseline-g.baseline) > 0.1*g.size || gap > limit || gap < -0.5*g.size {
			b.flush()
		} else {
			if gap > 0.15*g.size && g.r != ' ' {
				b.space()
			}
			if g.r == ' ' {
				g.font, g.size, g.bold = last.font, last.size, last.bold
			}
		}
	}
	b.current = append(b.current, g)
}

func (b *runBuilder) flush() {
	glyphs := b.current
	b.current = nil
	if len(glyphs) == 0 {
		return
	}
	var text strings.Builder
	// A space at the end of a line can be in the next column, so the place is that
	// of the letters.
	x0, x1 := math.Inf(1), math.Inf(-1)
	for _, g := range glyphs {
		text.WriteRune(g.r)
		if g.r != ' ' {
			x0, x1 = math.Min(x0, g.x0), math.Max(x1, g.x1)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return
	}
	first := glyphs[0]
	b.runs = append(b.runs, TextRun{
		X0: x0, X1: x1,
		Top:      first.baseline - 0.95*first.size,
		Bottom:   first.baseline + 0.25*first.size,
		Text:     text.String(),
		FontName: first.font,
		FontSize: first.size,
		Bold:     first.bold,
	})
}
