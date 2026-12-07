package application_test

import (
	"errors"
	"testing"

	"github.com/MegaByteLombardo/finance-tracker/internal/application"
	"github.com/MegaByteLombardo/finance-tracker/internal/creditcard"
	"github.com/MegaByteLombardo/finance-tracker/internal/dbtest"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
	"github.com/MegaByteLombardo/finance-tracker/internal/savings"
)

func TestRecordIndexAdjustmentAtomicAndIdempotent(t *testing.T) {
	t.Parallel()

	db := dbtest.New(t)
	ctx := t.Context()
	app := application.NewService(db, savings.NewService(db))
	cards := creditcard.NewService(db)
	ld := ledger.NewService(db)

	nominal, err := app.OpenCreditCard(ctx, application.OpenCreditCardInput{
		RequestKey: key(), Name: "Nominal", CurrencyCode: "VES",
		Terms: creditcard.TermsInput{StatementDay: 25, CreditLimit: ptr("1000.00"), Denomination: creditcard.Nominal},
	})
	if err != nil {
		t.Fatalf("open nominal: %v", err)
	}
	if _, err := app.RecordIndexAdjustment(ctx, application.RecordIndexAdjustmentInput{
		RequestKey: key(), CardAccountID: nominal.Account.ID, EffectiveDate: "2026-11-01",
		NewLimit: ptr("1200.00"),
	}); !errors.Is(err, creditcard.ErrNotIndexedCard) {
		t.Errorf("nominal card error = %v, want ErrNotIndexedCard", err)
	}

	indexed, err := app.OpenCreditCard(ctx, application.OpenCreditCardInput{
		RequestKey: key(), Name: "Plaza UVC", CurrencyCode: "VES",
		Terms: creditcard.TermsInput{
			StatementDay: 25, CreditLimit: ptr("170000.00"),
			Denomination: creditcard.Indexed, DenominationConfirmed: true,
		},
		OpeningDebt: ptr("170000.00"), OpeningDebtDate: "2026-10-01",
	})
	if err != nil {
		t.Fatalf("open indexed: %v", err)
	}
	cardID := indexed.Account.ID
	initialEvents, err := cards.ListLimitEvents(ctx, cardID)
	if err != nil {
		t.Fatalf("ListLimitEvents: %v", err)
	}
	if _, err := cards.UpdateLimitEvent(ctx, cardID, initialEvents[0].ID, creditcard.LimitChangeInput{
		EffectiveDate: "2026-10-01", Limit: "170000.00", Reason: creditcard.LimitInitial,
	}); err != nil {
		t.Fatalf("backdating initial limit event: %v", err)
	}

	// Adjust BOTH limit and debt using NEW_DEBT mode (170,000 -> 180,000 = +10,000 debt).
	reqKey := key()
	res, err := app.RecordIndexAdjustment(ctx, application.RecordIndexAdjustmentInput{
		RequestKey:    reqKey,
		CardAccountID: cardID,
		EffectiveDate: "2026-11-01",
		NewLimit:      ptr("180000.00"),
		DebtMode:      application.IndexDebtNewTotal,
		DebtAmount:    ptr("180000.00"),
		Notes:         ptr("Ajuste BCV noviembre"),
	})
	if err != nil {
		t.Fatalf("RecordIndexAdjustment: %v", err)
	}
	if res.LimitEvent == nil || res.LimitEvent.Reason != creditcard.LimitIndexation || res.LimitEvent.LimitMinor != 18000000 {
		t.Fatalf("unexpected limit event: %+v", res.LimitEvent)
	}
	if res.Transaction == nil || res.Transaction.AmountMinor != -1000000 || res.Transaction.Type != ledger.IndexAdjustment {
		t.Fatalf("unexpected transaction: %+v", res.Transaction)
	}

	// Replaying the same request_key returns the same result without duplicating rows.
	replay, err := app.RecordIndexAdjustment(ctx, application.RecordIndexAdjustmentInput{
		RequestKey:    reqKey,
		CardAccountID: cardID,
		EffectiveDate: "2026-11-01",
		NewLimit:      ptr("180000.00"),
		DebtMode:      application.IndexDebtNewTotal,
		DebtAmount:    ptr("180000.00"),
	})
	if err != nil {
		t.Fatalf("replay RecordIndexAdjustment: %v", err)
	}
	if replay.Transaction == nil || replay.Transaction.ID != res.Transaction.ID {
		t.Errorf("replay returned different tx: %+v vs %+v", replay.Transaction, res.Transaction)
	}

	// Verify card standing & balance.
	view, err := cards.Get(ctx, cardID)
	if err != nil {
		t.Fatalf("Get card: %v", err)
	}
	if view.Position.DebtMinor != 18000000 || *view.Card.CreditLimitMinor != 18000000 || view.Position.AvailableMinor != 0 {
		t.Errorf("unexpected position/card after adjustment: pos=%+v limit=%v", view.Position, view.Card.CreditLimitMinor)
	}

	// DELTA mode: +500.00 debt -> -50000 movement.
	deltaRes, err := app.RecordIndexAdjustment(ctx, application.RecordIndexAdjustmentInput{
		RequestKey:    key(),
		CardAccountID: cardID,
		EffectiveDate: "2026-11-05",
		DebtMode:      application.IndexDebtDelta,
		DebtAmount:    ptr("500.00"),
	})
	if err != nil {
		t.Fatalf("DELTA adjustment: %v", err)
	}
	if deltaRes.Transaction.AmountMinor != -50000 {
		t.Errorf("DELTA movement = %d, want -50000", deltaRes.Transaction.AmountMinor)
	}

	// Correcting the adjustment via UpdateCardIndexAdjustment.
	if _, err := app.UpdateCardIndexAdjustment(ctx, deltaRes.Transaction.ID, ledger.UpdateIndexAdjustmentInput{
		Amount: "-250.00", EffectiveDate: "2026-11-06", Description: ptr("Ajuste corregido"),
	}); err != nil {
		t.Fatalf("UpdateCardIndexAdjustment: %v", err)
	}
	bal, err := ld.GetAccountBalance(ctx, cardID)
	if err != nil {
		t.Fatalf("GetAccountBalance: %v", err)
	}
	if bal.BalanceMinor != -18025000 {
		t.Errorf("final balance = %d, want -18025000", bal.BalanceMinor)
	}

	// Limit-only adjustment works and is idempotent too.
	limitOnlyKey := key()
	limitOnly, err := app.RecordIndexAdjustment(ctx, application.RecordIndexAdjustmentInput{
		RequestKey:    limitOnlyKey,
		CardAccountID: cardID,
		EffectiveDate: "2026-11-10",
		NewLimit:      ptr("190000.00"),
	})
	if err != nil {
		t.Fatalf("limit-only adjustment: %v", err)
	}
	if limitOnly.Transaction != nil || *limitOnly.Card.CreditLimitMinor != 19000000 {
		t.Errorf("unexpected limit-only result: %+v", limitOnly)
	}
	events, err := cards.ListLimitEvents(ctx, cardID)
	if err != nil {
		t.Fatalf("ListLimitEvents: %v", err)
	}
	if len(events) != 3 {
		t.Errorf("limit events count = %d, want 3 (INITIAL + 2 INDEXATION)", len(events))
	}
}
