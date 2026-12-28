package analytics_test

import (
	"testing"

	"github.com/MegaByteLombardo/finance-tracker/internal/analytics"
	"github.com/MegaByteLombardo/finance-tracker/internal/category"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
)

func TestCategoryHistoryMultiCategoryPeaksDropsAndChanges(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	usd := w.open("Efectivo USD", "USD", "5000.00", "2026-09-01")
	food := w.category("Comida", category.Expense)
	transport := w.category("Transporte", category.Expense)
	leisure := w.category("Ocio", category.Expense)
	bonus := w.category("Bono", category.Income)

	// Previous 7-day period (today = 2026-10-05; current = Sep 29..Oct 5; prev = Sep 22..Sep 28).
	w.expense(usd, food, "100.00", "2026-09-25")
	w.expense(usd, transport, "50.00", "2026-09-24")

	// Current 7-day period.
	w.expense(usd, food, "50.00", "2026-09-30")
	w.expense(usd, food, "200.00", "2026-10-01") // peak; rise +150.00 (+300.00%)
	w.expense(usd, food, "50.00", "2026-10-02")  // drop -150.00 (-75.00%)
	w.expense(usd, transport, "25.00", "2026-10-03")
	w.expense(usd, leisure, "10.00", "2026-10-04")
	w.income(usd, "400.00", "2026-10-01")
	if _, err := w.ledger.RecordIncome(t.Context(), ledger.RecordIncomeInput{
		AccountID: usd, CategoryID: bonus, Amount: "150.00",
		PaymentMethodID: methodCash, EffectiveDate: "2026-10-02",
	}); err != nil {
		t.Fatalf("recording bonus income: %v", err)
	}

	// Non-flow events must never appear in category history.
	otherUSD := w.open("Banco USD", "USD", "1000.00", "2026-09-01")
	if _, err := w.ledger.RecordTransfer(t.Context(), ledger.RecordTransferInput{
		SourceAccountID: usd, DestinationAccountID: otherUSD,
		Amount: "200.00", EffectiveDate: "2026-10-02",
	}); err != nil {
		t.Fatalf("recording transfer: %v", err)
	}
	ves := w.open("Banco VES", "VES", "50000.00", "2026-09-01")
	if _, err := w.ledger.RecordExchange(t.Context(), ledger.RecordExchangeInput{
		SourceAccountID: ves, SourceAmount: "10000.00",
		DestinationAccountID: usd, DestinationAmount: "100.00",
		EffectiveDate: "2026-10-03",
	}); err != nil {
		t.Fatalf("recording exchange: %v", err)
	}

	// Explicit selection of Comida + Transporte.
	h, err := w.analytics.CategoryHistory(t.Context(), analytics.CategoryHistoryRequest{
		Preset:      analytics.Preset7D,
		Type:        ledger.Expense,
		CategoryIDs: []int64{food, transport},
		ExplicitIDs: true,
	})
	if err != nil {
		t.Fatalf("CategoryHistory: %v", err)
	}

	if h.PeriodTotalMinor != 33500 {
		t.Fatalf("PeriodTotalMinor = %d, want 33500 (transfers/exchanges/income excluded)", h.PeriodTotalMinor)
	}
	if len(h.Series) != 2 {
		t.Fatalf("len(Series) = %d, want 2", len(h.Series))
	}

	f := h.Series[0]
	if f.CategoryName != "Comida" || f.ColorIndex != 0 {
		t.Fatalf("series[0] = %q color %d, want Comida color 0", f.CategoryName, f.ColorIndex)
	}
	if f.TotalMinor != 30000 || f.PreviousTotalMinor != 10000 {
		t.Errorf("Comida totals = %d / prev %d, want 30000 / 10000", f.TotalMinor, f.PreviousTotalMinor)
	}
	if !f.Change.Defined || f.Change.AmountMinor != 20000 || !f.Change.Percent.Defined || f.Change.Percent.BasisPoints != 20000 {
		t.Errorf("Comida change = %+v, want +20000 (+200.00%%)", f.Change)
	}
	if !f.HasPeak || f.PeakMinor != 20000 || f.PeakDate.Format("2006-01-02") != "2026-10-01" {
		t.Errorf("Comida peak = %d on %s, want 20000 on 2026-10-01", f.PeakMinor, f.PeakDate.Format("2006-01-02"))
	}
	if !f.HasLow || f.LowMinor != 5000 || f.LowDate.Format("2006-01-02") != "2026-09-30" {
		t.Errorf("Comida low = %d on %s, want 5000 on 2026-09-30", f.LowMinor, f.LowDate.Format("2026-09-30"))
	}
	if !f.PeakToLowPercent.Defined || f.PeakToLowPercent.BasisPoints != -7500 {
		t.Errorf("Comida peak-to-low = %+v, want -7500 bp (-75.00%%)", f.PeakToLowPercent)
	}
	if !f.HasMaxRise || f.MaxRise.DeltaMinor != 15000 || f.MaxRise.Date.Format("2006-01-02") != "2026-10-01" || !f.MaxRise.Percent.Defined || f.MaxRise.Percent.BasisPoints != 30000 {
		t.Errorf("Comida max rise = %+v, want +15000 (+300.00%%) on 2026-10-01", f.MaxRise)
	}
	if !f.HasMaxDrop || f.MaxDrop.DeltaMinor != -15000 || f.MaxDrop.Date.Format("2006-01-02") != "2026-10-02" || !f.MaxDrop.Percent.Defined || f.MaxDrop.Percent.BasisPoints != -7500 {
		t.Errorf("Comida max drop = %+v, want -15000 (-75.00%%) on 2026-10-02", f.MaxDrop)
	}

	// Transport dropped from 50 -> 25 (-50%).
	tr := h.Series[1]
	if tr.ColorIndex != 1 {
		t.Errorf("Transporte color = %d, want 1", tr.ColorIndex)
	}
	if !tr.Change.Defined || tr.Change.AmountMinor != -2500 || !tr.Change.Percent.Defined || tr.Change.Percent.BasisPoints != -5000 {
		t.Errorf("Transporte change = %+v, want -2500 (-50.00%%)", tr.Change)
	}

	// Income view is strictly separated from expenses.
	inc, err := w.analytics.CategoryHistory(t.Context(), analytics.CategoryHistoryRequest{
		Preset:      analytics.Preset7D,
		Type:        ledger.Income,
		ExplicitIDs: false,
	})
	if err != nil {
		t.Fatalf("CategoryHistory(INCOME): %v", err)
	}
	if inc.PeriodTotalMinor != 55000 || len(inc.Series) != 2 {
		t.Fatalf("income total = %d, len = %d; want 55000 and 2", inc.PeriodTotalMinor, len(inc.Series))
	}
	if inc.Series[0].Change.Defined && inc.Series[0].Change.Percent.Defined {
		t.Errorf("income with zero previous period must have undefined percent, got %+v", inc.Series[0].Change.Percent)
	}
}

func TestCategoryHistoryExplicitClearAndAllPreset(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	usd := w.open("USD", "USD", "1000.00", "2026-09-01")
	food := w.category("Comida", category.Expense)
	w.expense(usd, food, "40.00", "2026-10-04")

	cleared, err := w.analytics.CategoryHistory(t.Context(), analytics.CategoryHistoryRequest{
		Preset:      analytics.Preset7D,
		Type:        ledger.Expense,
		ExplicitIDs: true,
	})
	if err != nil {
		t.Fatalf("CategoryHistory(clear): %v", err)
	}
	if len(cleared.Series) != 0 || len(cleared.Categories) != 1 {
		t.Errorf("cleared series=%d categories=%d, want 0 and 1", len(cleared.Series), len(cleared.Categories))
	}

	all, err := w.analytics.CategoryHistory(t.Context(), analytics.CategoryHistoryRequest{
		Preset: analytics.PresetAll,
		Type:   ledger.Expense,
	})
	if err != nil {
		t.Fatalf("CategoryHistory(ALL): %v", err)
	}
	if all.HasPrevious {
		t.Error("ALL preset must not have a previous period")
	}
	if len(all.Series) != 1 || all.Series[0].Change.Defined || all.Series[0].Change.Reason != analytics.ReasonNoPreviousPeriod {
		t.Errorf("ALL change = %+v, want undefined NO_PREVIOUS_PERIOD", all.Series[0].Change)
	}
}

func TestCategoryHistoryHandlesMissingFXRatesAndRefunds(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	usd := w.open("USD", "USD", "1000.00", "2026-09-01")
	ves := w.open("VES", "VES", "50000.00", "2026-09-01")
	clothes := w.category("Ropa", category.Expense)

	// Rate only on Oct 2; Oct 1 has NO rate -> gap day.
	w.rate("USD", "VES", "2026-10-02", "100")

	w.expense(ves, clothes, "5000.00", "2026-10-01") // missing FX
	w.expense(usd, clothes, "100.00", "2026-10-02")
	w.expense(ves, clothes, "2000.00", "2026-10-02") // 20.00 USD at rate 100
	if _, err := ledger.RecordRefundTx(t.Context(), w.db, ledger.RecordRefundInput{
		AccountID: usd, CategoryID: clothes, Amount: "30.00",
		PaymentMethodID: methodCash, EffectiveDate: "2026-10-02",
	}); err != nil {
		t.Fatalf("recording refund: %v", err)
	}

	h, err := w.analytics.CategoryHistory(t.Context(), analytics.CategoryHistoryRequest{
		Preset: analytics.Preset7D,
		Type:   ledger.Expense,
	})
	if err != nil {
		t.Fatalf("CategoryHistory: %v", err)
	}
	if len(h.Series) != 1 {
		t.Fatalf("len(Series) = %d, want 1", len(h.Series))
	}
	s := h.Series[0]
	if s.Complete || h.IncompleteDays != 1 {
		t.Errorf("Complete=%v IncompleteDays=%d, want false and 1", s.Complete, h.IncompleteDays)
	}
	// Oct 2 net: 100.00 + 20.00 - 30.00 (refund) = 90.00 USD (9000 minor).
	if s.TotalMinor != 9000 {
		t.Errorf("Ropa net total = %d, want 9000 (refund reduces expense)", s.TotalMinor)
	}
	if s.Change.Defined || s.Change.Reason != analytics.ReasonIncomplete {
		t.Errorf("Ropa change = %+v, want undefined INCOMPLETE", s.Change)
	}
	if len(h.Missing) != 1 || h.Missing[0].CurrencyCode != "VES" || h.Missing[0].ExpenseMinor != 500000 {
		t.Errorf("Missing = %+v, want 5000.00 VES", h.Missing)
	}

	// Verify Oct 1 is marked incomplete and Oct 2 is peak (9000) without stepping across gap.
	var oct1, oct2 *analytics.CategoryDayPoint
	for i := range s.Points {
		switch s.Points[i].Date.Format("2006-01-02") {
		case "2026-10-01":
			oct1 = &s.Points[i]
		case "2026-10-02":
			oct2 = &s.Points[i]
		}
	}
	if oct1 == nil || oct1.Complete {
		t.Errorf("Oct 1 must be marked incomplete, got %+v", oct1)
	}
	if oct2 == nil || !oct2.Complete || oct2.AmountMinor != 9000 {
		t.Errorf("Oct 2 = %+v, want complete 9000", oct2)
	}
	if s.HasMaxRise {
		t.Errorf("must not compute a day-over-day rise across an incomplete day, got %+v", s.MaxRise)
	}
}
