package artifact

import (
	"math"
	"regexp"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	maxMagnitude   = 1e150
	maxChartSeries = 24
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

func validateDecodedSize(message proto.Message, field string) error {
	if proto.Size(message) > contracts.MaxArtifactMarkupBytes {
		return invalid("decoded %s exceeds %d bytes", field, contracts.MaxArtifactMarkupBytes)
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
