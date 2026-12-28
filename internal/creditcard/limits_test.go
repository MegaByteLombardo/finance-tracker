package creditcard_test

import (
	"errors"
	"testing"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/application"
	"github.com/MegaByteLombardo/finance-tracker/internal/creditcard"
	"github.com/MegaByteLombardo/finance-tracker/internal/dbtest"
	"github.com/MegaByteLombardo/finance-tracker/internal/savings"
)

func TestLimitEventsSyncAndValidation(t *testing.T) {
	t.Parallel()

	db := dbtest.New(t)
	ctx := t.Context()
	app := application.NewService(db, savings.NewService(db))
	cards := creditcard.NewService(db)
	creditcard.SetClock(cards, today) // 2026-10-15

	opened, err := app.OpenCreditCard(ctx, application.OpenCreditCardInput{
		RequestKey: key(), Name: "Plaza Black", CurrencyCode: "VES",
		Terms: creditcard.TermsInput{StatementDay: 25, CreditLimit: ptr("1000.00"), Denomination: creditcard.Nominal},
	})
	if err != nil {
		t.Fatalf("OpenCreditCard: %v", err)
	}
	cardID := opened.Account.ID

	// Initial event is seeded automatically on open.
	events, err := cards.ListLimitEvents(ctx, cardID)
	if err != nil {
		t.Fatalf("ListLimitEvents: %v", err)
	}
	if len(events) != 1 || events[0].Reason != creditcard.LimitInitial || events[0].LimitMinor != 100000 {
		t.Fatalf("initial events = %+v", events)
	}

	// Refuses INDEXATION on a NOMINAL card.
	if _, err := cards.RecordLimitChange(ctx, cardID, creditcard.LimitChangeInput{
		EffectiveDate: "2026-10-15", Limit: "1200.00", Reason: creditcard.LimitIndexation,
	}); !errors.Is(err, creditcard.ErrNotIndexedCard) {
		t.Errorf("indexation on nominal error = %v, want ErrNotIndexedCard", err)
	}

	// Refuses future date.
	if _, err := cards.RecordLimitChange(ctx, cardID, creditcard.LimitChangeInput{
		EffectiveDate: "2026-10-16", Limit: "2000.00", Reason: creditcard.LimitIncrease,
	}); !errors.Is(err, creditcard.ErrInvalidLimitEvent) {
		t.Errorf("future date error = %v, want ErrInvalidLimitEvent", err)
	}

	// Record a backdated real increase and ensure sync still keeps the latest event's limit.
	// First replace the initial date to 2026-08-01 so 2026-09-01 is after it.
	if _, err := cards.UpdateLimitEvent(ctx, cardID, events[0].ID, creditcard.LimitChangeInput{
		EffectiveDate: "2026-08-01", Limit: "1000.00", Reason: creditcard.LimitInitial,
	}); err != nil {
		t.Fatalf("UpdateLimitEvent: %v", err)
	}

	// Refuses INCREASE <= previous limit.
	if _, err := cards.RecordLimitChange(ctx, cardID, creditcard.LimitChangeInput{
		EffectiveDate: "2026-09-01", Limit: "1000.00", Reason: creditcard.LimitIncrease,
	}); !errors.Is(err, creditcard.ErrInvalidLimitEvent) {
		t.Errorf("non-increasing INCREASE error = %v, want ErrInvalidLimitEvent", err)
	}

	inc, err := cards.RecordLimitChange(ctx, cardID, creditcard.LimitChangeInput{
		EffectiveDate: "2026-09-01", Limit: "2000.00", Reason: creditcard.LimitIncrease, Notes: ptr("Buen pago"),
	})
	if err != nil {
		t.Fatalf("RecordLimitChange increase: %v", err)
	}

	view, err := cards.Get(ctx, cardID)
	if err != nil {
		t.Fatalf("Get card: %v", err)
	}
	if view.Card.CreditLimitMinor == nil || *view.Card.CreditLimitMinor != 200000 {
		t.Errorf("synced CreditLimitMinor = %v, want 200000", view.Card.CreditLimitMinor)
	}

	// Deleting the increase reverts credit_cards.credit_limit_minor back to 100000.
	if err := cards.DeleteLimitEvent(ctx, cardID, inc.ID); err != nil {
		t.Fatalf("DeleteLimitEvent: %v", err)
	}
	view, err = cards.Get(ctx, cardID)
	if err != nil {
		t.Fatalf("Get card after delete: %v", err)
	}
	if view.Card.CreditLimitMinor == nil || *view.Card.CreditLimitMinor != 100000 {
		t.Errorf("after delete CreditLimitMinor = %v, want 100000", view.Card.CreditLimitMinor)
	}
}

func TestDeriveLimitEvaluationSeparatesIndexationFromRealGrowth(t *testing.T) {
	t.Parallel()

	d := func(s string) time.Time {
		t.Helper()
		tm, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatalf("parse date %q: %v", s, err)
		}
		return tm
	}

	events := []creditcard.LimitEvent{
		{ID: 1, EffectiveDate: d("2026-09-01"), LimitMinor: 17000000, Reason: creditcard.LimitInitial},    // 170,000 Bs @ 850 = 200 USD
		{ID: 2, EffectiveDate: d("2026-10-01"), LimitMinor: 18000000, Reason: creditcard.LimitIndexation}, // 180,000 Bs @ 900 = 200 USD (0 USD growth)
		{ID: 3, EffectiveDate: d("2026-11-01"), LimitMinor: 36000000, Reason: creditcard.LimitIncrease},   // 360,000 Bs @ 900 = 400 USD (+200 USD real)
	}

	standing := creditcard.Standing{
		Cycles: []creditcard.Cycle{
			{PeriodStart: d("2026-09-26"), ClosingDate: d("2026-10-25"), Status: creditcard.StatusPaid},
		},
		Placed: []creditcard.Placed{
			{Movement: creditcard.Movement{Date: d("2026-10-05"), AmountMinor: -9000000}, Role: creditcard.RoleDebit},
			{Movement: creditcard.Movement{Date: d("2026-10-20"), AmountMinor: 9000000}, Role: creditcard.RolePayment},
		},
	}

	convert := func(amountMinor int64, on time.Time) (int64, bool, error) {
		if on.Before(d("2026-10-01")) {
			return amountMinor / 850, true, nil // 170,000.00 / 850 = 200.00
		}
		return amountMinor / 900, true, nil
	}

	eval, err := creditcard.DeriveLimitEvaluation(events, standing, d("2026-11-15"), convert)
	if err != nil {
		t.Fatalf("DeriveLimitEvaluation: %v", err)
	}
	if !eval.HasHistory || eval.RealIncreaseCount != 1 || eval.IndexationCount != 1 {
		t.Fatalf("unexpected counts: %+v", eval)
	}
	// Real growth excludes the +10,000 Bs indexation and counts only the +180,000 Bs real increase.
	if eval.RealNetGrowthMinor != 18000000 {
		t.Errorf("RealNetGrowthMinor = %d, want 18000000", eval.RealNetGrowthMinor)
	}
	if eval.RealNetGrowthBaseMinor == nil || *eval.RealNetGrowthBaseMinor != 20000 {
		t.Errorf("RealNetGrowthBaseMinor = %v, want 20000 ($200.00)", eval.RealNetGrowthBaseMinor)
	}
	if !eval.HasDaysSinceLastReal || eval.DaysSinceLastReal != 14 {
		t.Errorf("DaysSinceLastReal = (%v, %d), want (true, 14)", eval.HasDaysSinceLastReal, eval.DaysSinceLastReal)
	}

	// Interval 2 (the real increase) saw 1 closed PAID cycle, 1 payment of 90,000 Bs, 50% peak utilization.
	last := eval.Intervals[2]
	if last.DaysSincePrev != 31 || last.CyclesClosed != 1 || last.CyclesPaid != 1 ||
		last.PaymentsCount != 1 || last.PaymentsTotalMinor != 9000000 ||
		!last.PeakUtilizationValid || last.PeakUtilizationBP != 5000 {
		t.Errorf("last interval context = %+v", last)
	}
}
