package artifact

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	maxMagnitude   = 1e150
	maxChartSeries = 24
	// MaxReportImageAlt caps the rune length of an ArtifactReportImage alt text.
	MaxReportImageAlt = 256
	// MaxReportImageCaption caps the rune length of an ArtifactReportImage caption.
	MaxReportImageCaption = 500
)

var stableID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func indexByID[T interface{ GetId() string }](entries []T, field string) (map[string]T, error) {
	index := make(map[string]T, len(entries))
	for _, entry := range entries {
		id := entry.GetId()
		if !stableID.MatchString(id) {
			return nil, invalid("%s ID must have 1 to 64 ASCII letters, digits, underscores, or hyphens", field)
		}
		if _, exists := index[id]; exists {
			return nil, invalid("%s has duplicate ID %q", field, id)
		}
		index[id] = entry
	}
	return index, nil
}

type reportTable struct {
	columns map[string]int
	rows    map[string]*leapmuxv1.ArtifactReportRow
	table   *leapmuxv1.ArtifactReportTable
}

// ValidateReport validates the references and limits that the protobuf schema
// cannot describe. Its caller also enforces the size of the source document.
func ValidateReport(report *leapmuxv1.ArtifactReport) error {
	if report.GetVersion() != SchemaVersion {
		return invalid("report version must be %d", SchemaVersion)
	}
	if err := ValidateMetadata(report.Title, report.Summary); err != nil {
		return err
	}
	if err := validateDecodedSize(report, "report"); err != nil {
		return err
	}
	if len(report.Blocks) == 0 || len(report.Blocks) > contracts.MaxArtifactBlocks {
		return invalid("report must have between 1 and %d blocks", contracts.MaxArtifactBlocks)
	}
	if len(report.Tables) > contracts.MaxArtifactBlocks || len(report.Filters) > contracts.MaxArtifactBlocks ||
		len(report.Sources) > contracts.MaxArtifactBlocks {
		return invalid("report tables, filters, and sources each have a limit of %d entries", contracts.MaxArtifactBlocks)
	}
	if _, err := indexByID(report.Blocks, "block"); err != nil {
		return err
	}
	tables, err := validateTables(report.Tables)
	if err != nil {
		return err
	}
	if _, err := indexByID(report.Filters, "filter"); err != nil {
		return err
	}
	for _, filter := range report.Filters {
		if err := validateLabel(filter.Label, "filter "+filter.Id+" label"); err != nil {
			return err
		}
		if _, err := tableColumn(tables, filter.TableId, filter.ColumnId); err != nil {
			return invalid("filter %s: %v", filter.Id, err)
		}
	}
	if _, err := indexByID(report.Sources, "source citation"); err != nil {
		return err
	}
	for _, citation := range report.Sources {
		if err := validateLabel(citation.Label, "citation "+citation.Id+" label"); err != nil {
			return err
		}
	}
	for _, block := range report.Blocks {
		if err := validateBlock(block, tables); err != nil {
			return err
		}
	}
	return nil
}

func validateDecodedSize(message proto.Message, field string) error {
	if proto.Size(message) > contracts.MaxArtifactMarkupBytes {
		return invalid("decoded %s exceeds %d bytes", field, contracts.MaxArtifactMarkupBytes)
	}
	return nil
}

func validateLabel(label, field string) error {
	if strings.TrimSpace(label) == "" || utf8.RuneCountInString(label) > contracts.MaxArtifactTitleChars {
		return invalid("%s must have between 1 and %d characters", field, contracts.MaxArtifactTitleChars)
	}
	return nil
}

func validateTables(input []*leapmuxv1.ArtifactReportTable) (map[string]reportTable, error) {
	if _, err := indexByID(input, "table"); err != nil {
		return nil, err
	}
	tables := make(map[string]reportTable, len(input))
	var totalRows, totalCells int
	for _, table := range input {
		field := "table " + table.Id
		if err := validateLabel(table.Title, field+" title"); err != nil {
			return nil, err
		}
		if len(table.Columns) == 0 || len(table.Columns) > contracts.MaxArtifactDelimitedColumns {
			return nil, invalid("%s must have between 1 and %d columns", field, contracts.MaxArtifactDelimitedColumns)
		}
		totalRows += len(table.Rows)
		if totalRows > contracts.MaxArtifactRows {
			return nil, invalid("%s exceeds the report limit of %d rows", field, contracts.MaxArtifactRows)
		}
		totalCells += len(table.Rows) * len(table.Columns)
		if totalCells > contracts.MaxArtifactDelimitedCells {
			return nil, invalid("%s exceeds the report limit of %d cells", field, contracts.MaxArtifactDelimitedCells)
		}
		if _, err := indexByID(table.Columns, field+" column"); err != nil {
			return nil, err
		}
		rows, err := indexByID(table.Rows, field+" row")
		if err != nil {
			return nil, err
		}
		columns := make(map[string]int, len(table.Columns))
		for index, column := range table.Columns {
			if err := validateLabel(column.Label, field+" column "+column.Id+" label"); err != nil {
				return nil, err
			}
			columns[column.Id] = index
		}
		for _, row := range table.Rows {
			if len(row.Cells) != len(table.Columns) {
				return nil, invalid("%s row %s requires %d cells", field, row.Id, len(table.Columns))
			}
			for index, cell := range row.Cells {
				if number, numeric := cell.GetValue().(*leapmuxv1.ArtifactReportCell_Number); numeric && !validMagnitude(number.Number) {
					return nil, invalid("%s row %s column %s requires a finite value within ±%g", field, row.Id, table.Columns[index].Id, maxMagnitude)
				}
			}
		}
		tables[table.Id] = reportTable{columns: columns, rows: rows, table: table}
	}
	return tables, nil
}

func tableColumn(tables map[string]reportTable, tableID, columnID string) (int, error) {
	index, ok := tables[tableID].columns[columnID]
	if !ok {
		return 0, invalid("unknown table %q or column %q", tableID, columnID)
	}
	return index, nil
}

func validateBlock(block *leapmuxv1.ArtifactReportBlock, tables map[string]reportTable) error {
	field := "block " + block.Id
	if err := validateLabel(block.Title, field+" title"); err != nil {
		return err
	}
	switch body := block.Body.(type) {
	case *leapmuxv1.ArtifactReportBlock_Markdown:
		if strings.TrimSpace(body.Markdown) == "" {
			return invalid("%s requires Markdown content", field)
		}
	case *leapmuxv1.ArtifactReportBlock_Metric:
		if err := validateLabel(body.Metric.GetLabel(), field+" metric label"); err != nil {
			return err
		}
		if strings.TrimSpace(body.Metric.GetValue()) == "" {
			return invalid("%s requires a metric value", field)
		}
	case *leapmuxv1.ArtifactReportBlock_TableId:
		if _, ok := tables[body.TableId]; !ok {
			return invalid("%s refers to unknown table %q", field, body.TableId)
		}
	case *leapmuxv1.ArtifactReportBlock_Chart:
		switch source := body.Chart.GetSource().(type) {
		case *leapmuxv1.ArtifactReportChart_Snapshot:
			return validateChart(source.Snapshot, field+" chart")
		case *leapmuxv1.ArtifactReportChart_Table:
			return validateTableChart(source.Table, tables, field+" chart")
		default:
			return invalid("%s requires a chart source", field)
		}
	case *leapmuxv1.ArtifactReportBlock_Mermaid:
		if strings.TrimSpace(body.Mermaid) == "" {
			return invalid("%s requires Mermaid source", field)
		}
	case *leapmuxv1.ArtifactReportBlock_Graph:
		return validateGraph(body.Graph, tables, field+" graph")
	case *leapmuxv1.ArtifactReportBlock_Image:
		return validateReportImage(body.Image, field+" image")
	default:
		return invalid("%s requires a body", field)
	}
	return nil
}

func validateReportImage(img *leapmuxv1.ArtifactReportImage, field string) error {
	if len(img.GetData()) == 0 {
		return invalid("%s requires raster data", field)
	}
	if _, err := inspectRaster(img.GetData()); err != nil {
		return invalid("%s: %v", field, err)
	}
	if utf8.RuneCountInString(img.GetAlt()) > MaxReportImageAlt {
		return invalid("%s alt exceeds %d characters", field, MaxReportImageAlt)
	}
	if utf8.RuneCountInString(img.GetCaption()) > MaxReportImageCaption {
		return invalid("%s caption exceeds %d characters", field, MaxReportImageCaption)
	}
	return nil
}

func validateTableChart(chart *leapmuxv1.ArtifactTableChart, tables map[string]reportTable, field string) error {
	switch chart.GetShape() {
	case leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_BAR, leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_LINE, leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_AREA:
	default:
		return invalid("%s requires bar, line, or area shape", field)
	}
	if _, err := tableColumn(tables, chart.TableId, chart.LabelColumnId); err != nil {
		return invalid("%s label: %v", field, err)
	}
	if len(chart.SeriesColumnIds) == 0 || len(chart.SeriesColumnIds) > maxChartSeries {
		return invalid("%s requires between 1 and %d series", field, maxChartSeries)
	}
	table := tables[chart.TableId]
	seen := make(map[string]struct{}, len(chart.SeriesColumnIds))
	for _, id := range chart.SeriesColumnIds {
		if _, exists := seen[id]; exists {
			return invalid("%s repeats series column %q", field, id)
		}
		seen[id] = struct{}{}
		column, err := tableColumn(tables, chart.TableId, id)
		if err != nil {
			return invalid("%s series: %v", field, err)
		}
		for _, row := range table.table.Rows {
			if _, numeric := row.Cells[column].GetValue().(*leapmuxv1.ArtifactReportCell_Number); !numeric {
				return invalid("%s requires a number in row %q, column %q", field, row.Id, id)
			}
		}
	}
	return nil
}

func validMagnitude(value float64) bool {
	return !math.IsNaN(value) && math.Abs(value) <= maxMagnitude
}

func chartShapeIsValid(shape leapmuxv1.ArtifactChartShape) bool {
	return shape >= leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_BAR &&
		shape <= leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_POLAR_AREA
}

func coordinateChart(shape leapmuxv1.ArtifactChartShape) bool {
	return shape == leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_SCATTER ||
		shape == leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_BUBBLE
}

func chartShapeFamily(shape leapmuxv1.ArtifactChartShape) int {
	switch shape {
	case leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_SCATTER, leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_BUBBLE:
		return 1
	case leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_BAR, leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_LINE,
		leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_AREA:
		return 2
	case leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_PIE, leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_DOUGHNUT:
		return 3
	default:
		// Radar and polar area use the existing chart table presentation.
		return 4
	}
}

func validateChart(chart *leapmuxv1.ArtifactChartSnapshot, field string) error {
	if !chartShapeIsValid(chart.GetShape()) {
		return invalid("%s requires a supported shape", field)
	}
	if len(chart.Series) > maxChartSeries || len(chart.Labels) > contracts.MaxArtifactRows {
		return invalid("%s allows at most %d labels and %d series", field, contracts.MaxArtifactRows, maxChartSeries)
	}
	if _, err := indexByID(chart.Series, field+" series"); err != nil {
		return err
	}
	for _, series := range chart.Series {
		shape := series.Shape
		if shape == leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_UNSPECIFIED {
			shape = chart.Shape
		}
		if !chartShapeIsValid(shape) || chartShapeFamily(shape) != chartShapeFamily(chart.Shape) {
			return invalid("%s series %s has an incompatible shape", field, series.Id)
		}
		if err := validateChartSeries(series, shape, field); err != nil {
			return err
		}
	}
	return nil
}

func validateChartSeries(series *leapmuxv1.ArtifactChartSeries, shape leapmuxv1.ArtifactChartShape, field string) error {
	field += " series " + series.Id
	switch data := series.Data.(type) {
	case *leapmuxv1.ArtifactChartSeries_Values:
		if coordinateChart(shape) || data.Values == nil {
			return invalid("%s requires coordinate data", field)
		}
		if len(data.Values.Values) > contracts.MaxArtifactRows {
			return invalid("%s allows at most %d values", field, contracts.MaxArtifactRows)
		}
		for _, value := range data.Values.Values {
			if !validMagnitude(value) {
				return invalid("%s values must be finite and within ±%g", field, maxMagnitude)
			}
		}
	case *leapmuxv1.ArtifactChartSeries_Points:
		if !coordinateChart(shape) || data.Points == nil {
			return invalid("%s requires categorical data", field)
		}
		if len(data.Points.Points) > contracts.MaxArtifactRows {
			return invalid("%s allows at most %d points", field, contracts.MaxArtifactRows)
		}
		for _, point := range data.Points.Points {
			if point == nil || !validMagnitude(point.X) || !validMagnitude(point.Y) {
				return invalid("%s coordinates must be finite and within ±%g", field, maxMagnitude)
			}
			if point.Radius != nil &&
				(shape != leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_BUBBLE || !validMagnitude(*point.Radius) || *point.Radius < 0) {
				return invalid("%s radius is supported for bubbles and must be between 0 and %g", field, maxMagnitude)
			}
		}
	default:
		return invalid("%s requires data", field)
	}
	return nil
}

func validateGraph(graph *leapmuxv1.ArtifactReportGraph, tables map[string]reportTable, field string) error {
	if len(graph.GetNodes()) == 0 || len(graph.Nodes) > contracts.MaxArtifactGraphNodes {
		return invalid("%s requires between 1 and %d nodes", field, contracts.MaxArtifactGraphNodes)
	}
	if len(graph.Edges) > contracts.MaxArtifactGraphEdges || len(graph.Steps) > contracts.MaxArtifactTimelineSteps {
		return invalid("%s allows up to %d edges and %d steps", field, contracts.MaxArtifactGraphEdges, contracts.MaxArtifactTimelineSteps)
	}
	nodes, err := indexByID(graph.Nodes, field+" node")
	if err != nil {
		return err
	}
	edges, err := indexByID(graph.Edges, field+" edge")
	if err != nil {
		return err
	}
	if _, err := indexByID(graph.Steps, field+" step"); err != nil {
		return err
	}
	for _, node := range graph.Nodes {
		if err := validateLabel(node.Label, field+" node "+node.Id+" label"); err != nil {
			return err
		}
	}
	for _, edge := range graph.Edges {
		if nodes[edge.From] == nil || nodes[edge.To] == nil {
			return invalid("%s edge %s refers to an unknown node", field, edge.Id)
		}
	}
	selected := tables[graph.SelectionTableId]
	if graph.SelectionTableId != "" && selected.rows == nil {
		return invalid("%s refers to unknown selection table %q", field, graph.SelectionTableId)
	}
	for _, step := range graph.Steps {
		stepField := fmt.Sprintf("%s step %s", field, step.Id)
		if err := validateLabel(step.Label, stepField+" label"); err != nil {
			return err
		}
		if strings.TrimSpace(step.Description) == "" || step.DurationMs < 100 || step.DurationMs > 10000 {
			return invalid("%s requires a description and a duration from 100 to 10000 ms", stepField)
		}
		if step.RowId != "" && selected.rows[step.RowId] == nil {
			return invalid("%s refers to unknown row %q", stepField, step.RowId)
		}
		if err := validateStepReferences(step.NodeIds, nodes, stepField+" node"); err != nil {
			return err
		}
		if err := validateStepReferences(step.EdgeIds, edges, stepField+" edge"); err != nil {
			return err
		}
	}
	return nil
}

func validateStepReferences[T any](ids []string, entries map[string]T, field string) error {
	if len(ids) > len(entries) {
		return invalid("%s selections exceed the number of declared entries", field)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, exists := entries[id]; !exists {
			return invalid("%s refers to unknown ID %q", field, id)
		}
		if _, duplicate := seen[id]; duplicate {
			return invalid("%s repeats ID %q", field, id)
		}
		seen[id] = struct{}{}
	}
	return nil
}
