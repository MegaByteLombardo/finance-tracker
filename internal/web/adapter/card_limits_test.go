package adapter_test

import (
	"log/slog"
	"testing"

	"github.com/MegaByteLombardo/finance-tracker/internal/dbtest"
	"github.com/MegaByteLombardo/finance-tracker/internal/fx"
	"github.com/MegaByteLombardo/finance-tracker/internal/web"
	"github.com/MegaByteLombardo/finance-tracker/internal/web/adapter"
)

func TestCardLimitEvaluationIntegration(t *testing.T) {
	t.Parallel()

	db := dbtest.New(t)
	ctx := t.Context()
	rates := fx.NewService(db, nil, slog.New(slog.DiscardHandler))
	svcs := adapter.New(db, nil, rates)

	// Record BCV reference rates: 850 on 2026-10-01, 900 on 2026-11-01.
	for _, r := range []struct{ date, rate string }{
		{"2026-10-01", "850.00"},
		{"2026-11-01", "900.00"},
	} {
		if _, err := svcs.Rates.CreateManual(ctx, web.CreateManualRateInput{
			BaseCurrencyCode: "USD", QuoteCurrencyCode: "VES", EffectiveDate: r.date, Rate: r.rate,
		}); err != nil {
			t.Fatalf("CreateManual rate %s: %v", r.date, err)
		}
	}

	cardID, err := svcs.Cards.Open(ctx, web.OpenCreditCardInput{
		RequestKey:   "adapter-open-000001",
		Name:         "Plaza UVC",
		CurrencyCode: "VES",
		Terms: web.CreditCardTermsInput{
			StatementDay:          25,
			CreditLimit:           ptr("170000.00"),
			Denomination:          "INDEXED",
			DenominationConfirmed: true,
		},
		OpeningDebt:     ptr("170000.00"),
		OpeningDebtDate: "2026-10-01",
	})
	if err != nil {
		t.Fatalf("Open card: %v", err)
	}

	// Backdate initial limit event to 2026-10-01.
	eval, err := svcs.Cards.LimitEvaluation(ctx, cardID)
	if err != nil {
		t.Fatalf("initial LimitEvaluation: %v", err)
	}
	if len(eval.Intervals) != 1 {
		t.Fatalf("initial intervals = %d, want 1", len(eval.Intervals))
	}
	if err := svcs.Cards.UpdateLimitEvent(ctx, cardID, eval.Intervals[0].Event.ID, web.CardLimitChangeInput{
		EffectiveDate: "2026-10-01", Limit: "170000.00", Reason: "INITIAL",
	}); err != nil {
		t.Fatalf("backdate initial limit: %v", err)
	}

	// Record indexation adjustment on 2026-11-01 (170,000 -> 180,000 Bs).
	limitStr := "180000.00"
	debtStr := "180000.00"
	if _, err := svcs.Cards.RecordIndexAdjustment(ctx, web.RecordIndexAdjustmentInput{
		RequestKey:    "adapter-idx-0000001",
		CardAccountID: cardID,
		EffectiveDate: "2026-11-01",
		NewLimit:      &limitStr,
		DebtMode:      "NEW_DEBT",
		DebtAmount:    &debtStr,
	}); err != nil {
		t.Fatalf("RecordIndexAdjustment: %v", err)
	}

	// Record a real credit line increase on 2026-11-15 (180,000 -> 360,000 Bs).
	if err := svcs.Cards.RecordLimitChange(ctx, cardID, web.CardLimitChangeInput{
		EffectiveDate: "2026-11-15", Limit: "360000.00", Reason: "INCREASE",
	}); err != nil {
		t.Fatalf("RecordLimitChange: %v", err)
	}

	eval, err = svcs.Cards.LimitEvaluation(ctx, cardID)
	if err != nil {
		t.Fatalf("LimitEvaluation: %v", err)
	}
	if eval.BaseCurrencyCode != "USD" || eval.RealIncreaseCount != 1 || eval.IndexationCount != 1 {
		t.Fatalf("unexpected eval summary: %+v", eval)
	}
	if eval.RealNetGrowthFormatted != "180000.00" || !eval.HasRealNetGrowthBase || eval.RealNetGrowthBaseFormatted != "200.00" {
		t.Errorf("real growth = (%s, base=%v %s), want (180000.00, true 200.00)",
			eval.RealNetGrowthFormatted, eval.HasRealNetGrowthBase, eval.RealNetGrowthBaseFormatted)
	}
	if eval.CurrentLimitFormatted != "360000.00" || !eval.HasCurrentBase || eval.CurrentBaseFormatted != "400.00" {
		t.Errorf("current limit = (%s, base=%v %s), want (360000.00, true 400.00)",
			eval.CurrentLimitFormatted, eval.HasCurrentBase, eval.CurrentBaseFormatted)
	}
}

func ptr(s string) *string { return &s }
