package web

import (
	"strings"
	"testing"
	"time"
)

func TestBuildCategoryHistoryChartIntegerGeometryAndMarkers(t *testing.T) {
	t.Parallel()

	d1 := time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC)
	d2 := d1.AddDate(0, 0, 1)
	d3 := d1.AddDate(0, 0, 2)
	d4 := d1.AddDate(0, 0, 3)

	history := CategoryHistory{
		Preset:           DashboardPreset7D,
		Type:             CategoryTypeExpense,
		PeriodFrom:       d1,
		PeriodTo:         d4,
		BaseCurrencyCode: "USD",
		BaseMinorUnit:    2,
		IncompleteDays:   1,
		Series: []CategorySeries{
			{
				CategoryID:   1,
				CategoryName: "Comida",
				ColorIndex:   0,
				Points: []CategoryDayPoint{
					{Date: d1, AmountMinor: 5000, AmountFormatted: "50.00", Complete: true, HasActivity: true, Count: 1},
					{Date: d2, AmountMinor: 20000, AmountFormatted: "200.00", Complete: true, HasActivity: true, Count: 1},
					{Date: d3, Complete: false, HasActivity: true, Count: 1},
					{Date: d4, AmountMinor: 8000, AmountFormatted: "80.00", Complete: true, HasActivity: true, Count: 1},
				},
				HasPeak:       true,
				PeakDayIndex:  1,
				PeakDate:      d2,
				PeakMinor:     20000,
				PeakFormatted: "200.00",
				HasLow:        true,
				LowDayIndex:   0,
				LowDate:       d1,
				LowMinor:      5000,
				LowFormatted:  "50.00",
			},
		},
	}

	chart := BuildCategoryHistoryChart(history)
	if !chart.HasData || chart.GapDays != 1 {
		t.Fatalf("HasData=%v GapDays=%d; want true and 1", chart.HasData, chart.GapDays)
	}
	if len(chart.YTicks) == 0 || !chart.YTicks[0].Zero || chart.YTicks[0].Y != chartHeight {
		t.Errorf("Y-axis must start at zero at bottom of canvas, got %+v", chart.YTicks)
	}
	if len(chart.Series) != 1 || len(chart.Series[0].Segments) != 2 {
		t.Fatalf("expected 2 segments broken by gap day, got %+v", chart.Series)
	}
	if strings.ContainsAny(chart.Series[0].Segments[0].Line, ".eE") {
		t.Errorf("SVG path contains non-integer characters: %q", chart.Series[0].Segments[0].Line)
	}
	if !chart.Series[0].Segments[1].Dot {
		t.Errorf("single complete day after gap must be drawn as a dot, got %+v", chart.Series[0].Segments[1])
	}
	if len(chart.Markers) != 2 {
		t.Fatalf("expected 2 markers (peak + drop/low), got %+v", chart.Markers)
	}
	if chart.Markers[0].Kind != "peak" || chart.Markers[0].Symbol != "▲" {
		t.Errorf("marker[0] = %+v, want peak ▲", chart.Markers[0])
	}
	if chart.Markers[1].Kind != "drop" || chart.Markers[1].Symbol != "▼" {
		t.Errorf("marker[1] = %+v, want drop ▼", chart.Markers[1])
	}
	if chart.Days[1].Items[0].Tag != "PICO" || chart.Days[2].Items[0].Complete {
		t.Errorf("unexpected tooltip day entries: %+v / %+v", chart.Days[1], chart.Days[2])
	}
}

func TestBuildCategoryHistoryChartEmptyState(t *testing.T) {
	t.Parallel()

	if c := BuildCategoryHistoryChart(CategoryHistory{}); c.HasData {
		t.Error("empty history must have HasData=false")
	}

	d1 := time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC)
	c := BuildCategoryHistoryChart(CategoryHistory{
		BaseCurrencyCode: "USD",
		BaseMinorUnit:    2,
		Series: []CategorySeries{{
			CategoryID: 1, CategoryName: "Comida",
			Points: []CategoryDayPoint{{Date: d1, Complete: false}},
		}},
	})
	if c.HasData {
		t.Error("all-gap history must have HasData=false")
	}
}
