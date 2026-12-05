package artifact

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// ParseDelimitedTable interprets CSV and TSV with the same record and quote
// rules. The returned cells contain text, including formula-like input.
func ParseDelimitedTable(kind leapmuxv1.ArtifactKind, data []byte) (*leapmuxv1.ArtifactReportTable, error) {
	if err := validateMarkupBytes(data); err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, invalid("delimited source must be UTF-8")
	}

	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV:
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV:
		reader.Comma = '\t'
	default:
		return nil, invalid("unsupported delimited table kind %s", kind)
	}

	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, invalid("delimited source requires a header record")
	}
	if err != nil {
		return nil, invalid("delimited header: %v", err)
	}
	if len(header) > contracts.MaxArtifactDelimitedColumns {
		return nil, invalid("delimited record 1, field %d: header exceeds %d columns",
			contracts.MaxArtifactDelimitedColumns+1, contracts.MaxArtifactDelimitedColumns)
	}

	table := &leapmuxv1.ArtifactReportTable{Id: "data", Title: "Data"}
	for index, label := range header {
		table.Columns = append(table.Columns, &leapmuxv1.ArtifactReportColumn{
			Id:    "col-" + strconv.Itoa(index+1),
			Label: label,
		})
	}
	for record := 1; ; record++ {
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return table, nil
		}
		if errors.Is(err, csv.ErrFieldCount) {
			return nil, invalid("delimited record %d, field %d: expected %d fields, found %d",
				record+1, min(len(header), len(cells))+1, len(header), len(cells))
		}
		if err != nil {
			return nil, invalid("delimited record %d: %v", record+1, err)
		}
		if record > contracts.MaxArtifactRows {
			return nil, invalid("delimited record %d, field 1: exceeds the limit of %d data rows", record+1, contracts.MaxArtifactRows)
		}
		if record*len(header) > contracts.MaxArtifactDelimitedCells {
			field := contracts.MaxArtifactDelimitedCells - (record-1)*len(header) + 1
			return nil, invalid("delimited record %d, field %d: exceeds the limit of %d cells", record+1, field, contracts.MaxArtifactDelimitedCells)
		}
		row := &leapmuxv1.ArtifactReportRow{
			Id:    fmt.Sprintf("row-%d", record),
			Cells: make([]*leapmuxv1.ArtifactReportCell, 0, len(cells)),
		}
		for _, cell := range cells {
			row.Cells = append(row.Cells, &leapmuxv1.ArtifactReportCell{
				Value: &leapmuxv1.ArtifactReportCell_Text{Text: cell},
			})
		}
		table.Rows = append(table.Rows, row)
	}
}
