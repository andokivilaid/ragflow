//go:build cgo

package chunker

import (
	"errors"
	"fmt"
	"math"

	"ragflow/internal/deepdoc/parser/pdf/pdfium"
	"ragflow/internal/ingestion/component/chunker/wording"
)

// readWordingPages reads the text of a PDF with its positions and fonts.
func readWordingPages(data []byte) ([]wording.Page, error) {
	document, err := pdfium.OpenDocument(data)
	if err != nil {
		return nil, fmt.Errorf("cannot open the PDF: %w", err)
	}
	defer document.Close()
	allowed, err := document.AllowsCopy()
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errors.New("the author of this PDF does not permit the extraction of its text")
	}
	count, err := document.PageCount()
	if err != nil {
		return nil, err
	}
	pages := make([]wording.Page, count)
	for i := range pages {
		page, err := document.ExtractRuns(i)
		if err != nil {
			return nil, err
		}
		pages[i] = wordingPage(page)
	}
	return pages, nil
}

func wordingPage(page pdfium.PageRuns) wording.Page {
	const unit = wording.UnitsPerPoint
	out := wording.Page{Width: page.Width * unit, Height: page.Height * unit}
	for _, run := range page.Runs {
		out.Pieces = append(out.Pieces, wording.Piece{
			X0: run.X0 * unit, X1: run.X1 * unit, Top: run.Top * unit, Height: (run.Bottom - run.Top) * unit,
			Text: run.Text, Bold: run.Bold, Size: math.Round(run.FontSize * unit),
		})
	}
	for _, box := range page.Images {
		out.Pictures = append(out.Pictures, wording.Box{
			X0: box[0] * unit, Top: box[1] * unit, X1: box[2] * unit, Bottom: box[3] * unit,
		})
	}
	return out
}
