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

func validateDecodedChartSize(chart *leapmuxv1.ArtifactChartSnapshot) error {
	if proto.Size(chart) > contracts.MaxArtifactMarkupBytes {
		return invalid("decoded chart exceeds %d bytes", contracts.MaxArtifactMarkupBytes)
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

func validateChart(chart *leapmuxv1.ArtifactChartSnapshot) error {
	if !chartShapeIsValid(chart.GetShape()) {
		return invalid("chart requires a supported shape")
	}
	if len(chart.Series) > maxChartSeries || len(chart.Labels) > contracts.MaxArtifactRows {
		return invalid("chart allows at most %d labels and %d series", contracts.MaxArtifactRows, maxChartSeries)
	}
	seenIDs := make(map[string]struct{}, len(chart.Series))
	for _, series := range chart.Series {
		id := series.GetId()
		if !stableID.MatchString(id) {
			return invalid("chart series ID must have 1 to 64 ASCII letters, digits, underscores, or hyphens")
		}
		if _, exists := seenIDs[id]; exists {
			return invalid("chart series has duplicate ID %q", id)
		}
		seenIDs[id] = struct{}{}
	}
	for _, series := range chart.Series {
		shape := series.Shape
		if shape == leapmuxv1.ArtifactChartShape_ARTIFACT_CHART_SHAPE_UNSPECIFIED {
			shape = chart.Shape
		}
		if !chartShapeIsValid(shape) || chartShapeFamily(shape) != chartShapeFamily(chart.Shape) {
			return invalid("chart series %s has an incompatible shape", series.Id)
		}
		if err := validateChartSeries(series, shape); err != nil {
			return err
		}
	}
	return nil
}

func validateChartSeries(series *leapmuxv1.ArtifactChartSeries, shape leapmuxv1.ArtifactChartShape) error {
	field := "chart series " + series.Id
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
