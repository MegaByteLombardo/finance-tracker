package web

import (
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sampleDrilldown() CategoryDrilldown {
	desc := "Almuerzo"
	refDesc := "Devolución parcial"
	pm := "Cash"
	return CategoryDrilldown{
		CategoryID:       7,
		CategoryName:     "Comida",
		FlowType:         TransactionTypeExpense,
		From:             time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		To:               time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC),
		BaseCurrencyCode: "USD",
		Count:            3,
		UnvaluedCount:    1,
		Complete:         false,
		TotalMinor:       3000,
		TotalFormatted:   "30.00",
		Transactions: []CategoryDrilldownItem{
			{
				TransactionID: 101, Type: TransactionTypeExpense,
				Date: time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC), Description: &desc,
				CategoryID: 7, CategoryName: "Comida", AccountName: "Mercantil USD", PaymentMethodName: &pm,
				CurrencyCode: "USD", AmountMinor: -4000, AmountFormatted: "-40.00",
				BaseMinor: 4000, BaseFormatted: "40.00", Valued: true,
			},
			{
				TransactionID: 102, Type: TransactionTypeRefund,
				Date: time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC), Description: &refDesc,
				CategoryID: 7, CategoryName: "Comida", AccountName: "Mercantil USD", PaymentMethodName: &pm,
				CurrencyCode: "USD", AmountMinor: 1000, AmountFormatted: "10.00",
				BaseMinor: -1000, BaseFormatted: "-10.00", Valued: true,
			},
			{
				TransactionID: 103, Type: TransactionTypeExpense,
				Date:       time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC),
				CategoryID: 7, CategoryName: "Comida", AccountName: "Banesco VES", PaymentMethodName: &pm,
				CurrencyCode: "VES", AmountMinor: -50000, AmountFormatted: "-500.00",
				Valued: false,
			},
		},
	}
}

func TestCategoryTransactionsEndpointHTMXAndFullPage(t *testing.T) {
	t.Parallel()

	fs := NewFakeServices()
	svcs := fs.BuildServices()
	fs.Analytics.SetDrilldown(sampleDrilldown())
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), svcs, DefaultConfig())

	target := "/analytics/category-transactions?category_id=7&type=EXPENSE&from=2026-09-01&to=2026-09-30&prev_from=2026-08-01&prev_to=2026-08-31&return_to=%2Frecap%3Fperiod%3Dmonth"

	// 1. HTMX request returns partial modal fragment (no DOCTYPE).
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("htmx status = %d, body = %s", rec.Code, rec.Body.String())
	}
	partial := html.UnescapeString(rec.Body.String())
	if strings.Contains(partial, "<!DOCTYPE html>") {
		t.Error("htmx response must be a partial fragment, not a full HTML document")
	}
	for _, want := range []string{
		`role="dialog"`,
		"Comida",
		"Egresos",
		"30.00",
		"Devolución",
		"reduce gasto",
		"sin tasa",
		"/transactions/101/edit?return_to=%2Frecap%3Fperiod%3Dmonth",
		"/refunds/102/edit?return_to=%2Frecap%3Fperiod%3Dmonth",
		"scope=previous",
	} {
		if !strings.Contains(partial, want) {
			t.Errorf("htmx partial missing %q", want)
		}
	}

	// 2. Direct navigation returns full desktop page.
	fullRec := get(t, router, target)
	if fullRec.Code != http.StatusOK {
		t.Fatalf("full page status = %d", fullRec.Code)
	}
	full := html.UnescapeString(body(t, fullRec))
	if !strings.Contains(full, "<!DOCTYPE html>") || !strings.Contains(full, "Comida") {
		t.Error("direct navigation must return full HTML page with category details")
	}

	// 3. Switching to scope=previous queries the previous period bounds.
	prevRec := get(t, router, target+"&scope=previous")
	if prevRec.Code != http.StatusOK {
		t.Fatalf("previous scope status = %d", prevRec.Code)
	}
	gotReq := fs.Analytics.DrilldownRequests[len(fs.Analytics.DrilldownRequests)-1]
	if gotReq.From.Format(time.DateOnly) != "2026-08-01" || gotReq.To.Format(time.DateOnly) != "2026-08-31" {
		t.Errorf("scope=previous queried %s..%s, want 2026-08-01..2026-08-31",
			gotReq.From.Format(time.DateOnly), gotReq.To.Format(time.DateOnly))
	}

	// 4. Mobile return_to renders mobile layout cleanly.
	mobRec := get(t, router, "/analytics/category-transactions?category_id=7&type=EXPENSE&from=2026-09-01&to=2026-09-30&return_to=%2Fmobile%2Frecap")
	if mobRec.Code != http.StatusOK {
		t.Fatalf("mobile full page status = %d", mobRec.Code)
	}
	if !strings.Contains(body(t, mobRec), "mobile-device-container") {
		t.Error("mobile return_to did not render mobile layout")
	}
}

func TestCategoryTransactionsRejectsInvalidParamsAndOpenRedirect(t *testing.T) {
	t.Parallel()

	fs := NewFakeServices()
	svcs := fs.BuildServices()
	fs.Analytics.SetDrilldown(sampleDrilldown())
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), svcs, DefaultConfig())

	for _, bad := range []string{
		"/analytics/category-transactions?category_id=7&type=TRANSFER&from=2026-09-01&to=2026-09-30",
		"/analytics/category-transactions?category_id=abc&type=EXPENSE&from=2026-09-01&to=2026-09-30",
		"/analytics/category-transactions?category_id=0&type=EXPENSE&from=2026-09-01&to=2026-09-30",
		"/analytics/category-transactions?category_id=7&type=EXPENSE&from=2026-09-30&to=2026-09-01",
		"/analytics/category-transactions?other=1&exclude=bad&type=EXPENSE&from=2026-09-01&to=2026-09-30",
	} {
		rec := get(t, router, bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", bad, rec.Code)
		}
	}

	// Open redirect in return_to falls back to "/".
	rec := get(t, router, "/analytics/category-transactions?category_id=7&type=EXPENSE&from=2026-09-01&to=2026-09-30&return_to=%2F%2Fevil.example")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(body(t, rec), "evil.example") {
		t.Error("unsafe return_to leaked into rendered HTML")
	}

	// Missing category with zero rows returns 404.
	fs2 := NewFakeServices()
	router2 := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), fs2.BuildServices(), DefaultConfig())
	rec404 := get(t, router2, "/analytics/category-transactions?category_id=999&type=EXPENSE&from=2026-09-01&to=2026-09-30")
	if rec404.Code != http.StatusNotFound {
		t.Errorf("nonexistent category status = %d, want 404", rec404.Code)
	}
}

func TestDashboardAndRecapRenderCategoryDrilldownLinks(t *testing.T) {
	t.Parallel()

	// Dashboard & mobile dashboard links.
	d := sampleAnalytics()
	d.CashFlow.IncomeCategories = []CategoryAmount{
		{CategoryID: 11, CategoryName: "Salario", AmountMinor: 300000, AmountFormatted: "3000.00", Count: 1},
	}
	d.Spending.Categories = []CategoryComparison{
		{
			CategoryID: 7, CategoryName: "Supermercado", CurrentFormatted: "900.00", PreviousFormatted: "800.00",
			Change: Change{Defined: true, AmountMinor: 10000, Percent: Ratio{BasisPoints: 1250, Defined: true, Formatted: "12.50"}},
			Share:  Ratio{BasisPoints: 4167, Defined: true, Formatted: "41.67"},
		},
		{
			Other: true, CategoryName: "Otras categorías", CurrentFormatted: "100.00", PreviousFormatted: "50.00",
			Change: Change{Defined: true, AmountMinor: 5000, Percent: Ratio{BasisPoints: 10000, Defined: true, Formatted: "100.00"}},
			Share:  Ratio{BasisPoints: 463, Defined: true, Formatted: "4.63"},
		},
	}
	_, fetchDash := analyticsRouter(t, &d, nil)
	_, dashPage := fetchDash("/")
	for _, want := range []string{
		`category_id=11`,
		`type=INCOME`,
		`category_id=7`,
		`type=EXPENSE`,
		`other=1`,
		`exclude=7`,
		`hx-target="#drilldown-root"`,
		`id="drilldown-root"`,
	} {
		if !strings.Contains(dashPage, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}

	_, mobDashPage := fetchDash("/mobile")
	for _, want := range []string{`category_id=11`, `category_id=7`, `other=1`, `hx-target="#drilldown-root"`} {
		if !strings.Contains(mobDashPage, want) {
			t.Errorf("mobile dashboard missing %q", want)
		}
	}

	// Recap & mobile recap links.
	r := sampleRecap()
	r.ExpenseCategories[0].CategoryID = 21 // Comida (up)
	r.ExpenseCategories[1].CategoryID = 22 // Ocio (gone/down)
	r.ExpenseCategories[2].CategoryID = 23 // Viajes (new/up)
	r.IncomeCategories[0].CategoryID = 31  // Salario
	_, fetchRecap := recapRouter(t, &r, nil)
	_, recapPage := fetchRecap("/recap")
	for _, want := range []string{
		`category_id=21`,
		`category_id=22`,
		`category_id=23`,
		`category_id=31`,
		`prev_from=2026-08-01`,
		`prev_to=2026-08-31`,
		`hx-target="#drilldown-root"`,
	} {
		if !strings.Contains(recapPage, want) {
			t.Errorf("recap missing %q", want)
		}
	}

	_, mobRecapPage := fetchRecap("/mobile/recap")
	for _, want := range []string{`category_id=21`, `category_id=22`, `prev_from=2026-08-01`, `hx-target="#drilldown-root"`} {
		if !strings.Contains(mobRecapPage, want) {
			t.Errorf("mobile recap missing %q", want)
		}
	}
}
