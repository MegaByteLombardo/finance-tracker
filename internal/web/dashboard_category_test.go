package web

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func sampleCategoryHistory() CategoryHistory {
	d1 := time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC)
	d2 := d1.AddDate(0, 0, 1)
	d3 := d1.AddDate(0, 0, 2)
	return CategoryHistory{
		Preset:                         DashboardPreset7D,
		Type:                           CategoryTypeExpense,
		PeriodFrom:                     d1,
		PeriodTo:                       d3,
		PreviousFrom:                   d1.AddDate(0, 0, -3),
		PreviousTo:                     d1.AddDate(0, 0, -1),
		HasPrevious:                    true,
		BaseCurrencyCode:               "USD",
		BaseMinorUnit:                  2,
		PeriodTotalMinor:               35000,
		PeriodTotalFormatted:           "350.00",
		PreviousPeriodTotalMinor:       25000,
		PreviousPeriodTotalFormatted:   "250.00",
		PeriodComplete:                 true,
		PreviousPeriodComplete:         true,
		SelectedTotalMinor:             35000,
		SelectedTotalFormatted:         "350.00",
		SelectedPreviousTotalMinor:     25000,
		SelectedPreviousTotalFormatted: "250.00",
		SelectedComplete:               true,
		SelectedShare:                  Ratio{BasisPoints: 10000, Defined: true, Formatted: "100.00"},
		SelectedChange: Change{
			Defined: true, AmountMinor: 10000, AmountFormatted: "100.00",
			Percent: Ratio{BasisPoints: 4000, Defined: true, Formatted: "40.00"},
		},
		Categories: []CategorySummary{
			{CategoryID: 10, CategoryName: "Supermercado", TotalMinor: 25000, TotalFormatted: "250.00", Selected: true, ColorIndex: 0},
			{CategoryID: 20, CategoryName: "Transporte", TotalMinor: 10000, TotalFormatted: "100.00", Selected: true, ColorIndex: 1},
		},
		Series: []CategorySeries{
			{
				CategoryID: 10, CategoryName: "Supermercado", ColorIndex: 0,
				Points: []CategoryDayPoint{
					{Date: d1, AmountMinor: 5000, AmountFormatted: "50.00", Complete: true, HasActivity: true, Count: 1},
					{Date: d2, AmountMinor: 15000, AmountFormatted: "150.00", Complete: true, HasActivity: true, Count: 1},
					{Date: d3, AmountMinor: 5000, AmountFormatted: "50.00", Complete: true, HasActivity: true, Count: 1},
				},
				TotalMinor: 25000, TotalFormatted: "250.00",
				PreviousTotalMinor: 20000, PreviousTotalFormatted: "200.00",
				Complete: true, PreviousComplete: true,
				Share:   Ratio{BasisPoints: 7143, Defined: true, Formatted: "71.43"},
				Change:  Change{Defined: true, AmountMinor: 5000, AmountFormatted: "50.00", Percent: Ratio{BasisPoints: 2500, Defined: true, Formatted: "25.00"}},
				HasPeak: true, PeakDayIndex: 1, PeakDate: d2, PeakMinor: 15000, PeakFormatted: "150.00",
				HasLow: true, LowDayIndex: 0, LowDate: d1, LowMinor: 5000, LowFormatted: "50.00",
				PeakToLowPercent: Ratio{BasisPoints: -6667, Defined: true, Formatted: "-66.67"},
				HasMaxRise:       true, MaxRise: CategoryStep{
					DayIndex: 1, Date: d2, FromDate: d1, FromMinor: 5000, ToMinor: 15000,
					DeltaMinor: 10000, DeltaFormatted: "100.00",
					Percent: Ratio{BasisPoints: 20000, Defined: true, Formatted: "200.00"},
				},
				HasMaxDrop: true, MaxDrop: CategoryStep{
					DayIndex: 2, Date: d3, FromDate: d2, FromMinor: 15000, ToMinor: 5000,
					DeltaMinor: -10000, DeltaFormatted: "-100.00",
					Percent: Ratio{BasisPoints: -6667, Defined: true, Formatted: "-66.67"},
				},
			},
			{
				CategoryID: 20, CategoryName: "Transporte", ColorIndex: 1,
				Points: []CategoryDayPoint{
					{Date: d1, AmountMinor: 2000, AmountFormatted: "20.00", Complete: true, HasActivity: true, Count: 1},
					{Date: d2, AmountMinor: 4000, AmountFormatted: "40.00", Complete: true, HasActivity: true, Count: 1},
					{Date: d3, AmountMinor: 4000, AmountFormatted: "40.00", Complete: true, HasActivity: true, Count: 1},
				},
				TotalMinor: 10000, TotalFormatted: "100.00",
				PreviousTotalMinor: 5000, PreviousTotalFormatted: "50.00",
				Complete: true, PreviousComplete: true,
				Share:   Ratio{BasisPoints: 2857, Defined: true, Formatted: "28.57"},
				Change:  Change{Defined: true, AmountMinor: 5000, AmountFormatted: "50.00", Percent: Ratio{BasisPoints: 10000, Defined: true, Formatted: "100.00"}},
				HasPeak: true, PeakDayIndex: 1, PeakDate: d2, PeakMinor: 4000, PeakFormatted: "40.00",
			},
		},
	}
}

func TestDashboardCategoryHistoryRendersControlsChartAndComparisons(t *testing.T) {
	t.Parallel()

	d := sampleAnalytics()
	fs, fetch := analyticsRouter(t, &d, nil)
	fs.Analytics.SetCategoryHistory(sampleCategoryHistory())

	status, page := fetch("/?period=30D&chart=90D&cat_ids=10,20&cat_chart=7D&cat_type=EXPENSE")
	if status != 200 {
		t.Fatalf("status = %d", status)
	}

	if got := fs.Analytics.CategoryHistoryRequests; len(got) != 1 {
		t.Fatalf("CategoryHistoryRequests = %d, want 1", len(got))
	} else {
		req := got[0]
		if req.Preset != DashboardPreset7D || req.Type != CategoryTypeExpense || !req.ExplicitIDs || len(req.CategoryIDs) != 2 || req.CategoryIDs[0] != 10 || req.CategoryIDs[1] != 20 {
			t.Errorf("unexpected CategoryHistoryRequest: %+v", req)
		}
	}

	for _, phrase := range []string{
		`id="category-history"`,
		`hx-select="#category-history"`,
		`hx-target="#category-history"`,
		`Evolución por categorías`,
		`Supermercado`,
		`Transporte`,
		`value="10" checked`,
		`value="20" checked`,
		`cat-chart-data`,
		`"tag":"PICO"`,
		`"tag":"BAJADA"`,
		`▲ 150.00`,
		`30 sep 2026`,
		`▼ -100.00 (-66.67%)`,
		`+100.00 (+200.00%)`,
		`71.43%`,
		`+25.00%`,
		`Total seleccionadas`,
		`350.00`,
		`/static/js/category_chart_tooltip.js`,
		// Page period & net worth chart links preserve cat_* params
		`cat_type=EXPENSE&cat_chart=7D&cat_ids=10,20`,
	} {
		if !strings.Contains(page, phrase) {
			t.Errorf("dashboard missing %q", phrase)
		}
	}

	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), fs.BuildServices(), DefaultConfig())
	if rec := get(t, router, "/static/js/category_chart_tooltip.js"); rec.Code != 200 {
		t.Errorf("category_chart_tooltip.js status = %d, want 200", rec.Code)
	}
}

func TestCategoryChartParamParsing(t *testing.T) {
	t.Parallel()

	// Repeated checkbox values from native GET form
	d := sampleAnalytics()
	fs, fetch := analyticsRouter(t, &d, nil)
	fetch("/?cat_ids=5&cat_ids=8&cat_ids_set=1&cat_type=INCOME&cat_chart=90D")
	req := fs.Analytics.CategoryHistoryRequests[0]
	if req.Type != CategoryTypeIncome || req.Preset != DashboardPreset90D || !req.ExplicitIDs {
		t.Errorf("unexpected req: %+v", req)
	}
	if len(req.CategoryIDs) != 2 || req.CategoryIDs[0] != 5 || req.CategoryIDs[1] != 8 {
		t.Errorf("CategoryIDs = %v, want [5 8]", req.CategoryIDs)
	}

	// Explicit clear
	fetch("/?cat_ids=none")
	req = fs.Analytics.CategoryHistoryRequests[1]
	if !req.ExplicitIDs || len(req.CategoryIDs) != 0 {
		t.Errorf("clear req = %+v, want ExplicitIDs=true with empty IDs", req)
	}
}
