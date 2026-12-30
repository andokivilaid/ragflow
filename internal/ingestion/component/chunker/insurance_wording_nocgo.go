//go:build !cgo

package chunker

import (
	"errors"

	"ragflow/internal/ingestion/component/chunker/wording"
)

func readWordingPages([]byte) ([]wording.Page, error) {
	return nil, errors.New("this build cannot read PDF files (it has no cgo)")
}
