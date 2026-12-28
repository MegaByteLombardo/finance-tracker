package migrations_test

import (
	"testing"

	"github.com/MegaByteLombardo/finance-tracker/internal/dbtest"
)

func TestIndexAdjustmentTransactionConstraints(t *testing.T) {
	t.Parallel()

	db := dbtest.New(t)
	ctx := t.Context()
	cat := seedCategory(t, db, "Varios", "EXPENSE")

	cases := map[string]struct {
		category any
		method   any
		accepted bool
	}{
		"valid without category or method": {nil, nil, true},
		"rejected with category":           {cat, nil, false},
		"rejected with payment method":     {nil, methodPOS, false},
		"rejected with both":               {cat, methodPOS, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			localDB := dbtest.New(t)
			_, err := localDB.ExecContext(ctx, insertTransaction, "INDEX_ADJUSTMENT", tc.category, tc.method, "Ajuste UVC", "2026-11-15")
			if tc.accepted && err != nil {
				t.Fatalf("refused valid INDEX_ADJUSTMENT: %v", err)
			}
			if !tc.accepted && err == nil {
				t.Fatal("accepted invalid INDEX_ADJUSTMENT")
			}
		})
	}
}

func TestCreditLimitEventsConstraints(t *testing.T) {
	t.Parallel()

	db := dbtest.New(t)
	ctx := t.Context()

	res, err := db.ExecContext(ctx, insertAccount, "Plaza UVC", "CREDIT_CARD", nil, "VES", "Banco Plaza", 1)
	if err != nil {
		t.Fatalf("seeding card account: %v", err)
	}
	cardID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("reading account id: %v", err)
	}
	if _, err := db.ExecContext(ctx, insertCreditCard, cardID, nil, 17000000, 25, 20, 0, "INDEXED", 1, nil); err != nil {
		t.Fatalf("seeding credit card: %v", err)
	}

	cases := map[string]struct {
		cardID   any
		date     any
		limit    any
		reason   any
		notes    any
		accepted bool
	}{
		"valid increase":   {cardID, "2026-11-15", 25000000, "INCREASE", "Buen historial", true},
		"valid indexation": {cardID, "2026-11-16", 18000000, "INDEXATION", nil, true},
		"valid decrease":   {cardID, "2026-11-17", 15000000, "DECREASE", nil, true},
		"valid correction": {cardID, "2026-11-18", 19000000, "CORRECTION", "Corrección manual", true},
		"unknown card":     {99999, "2026-11-15", 18000000, "INCREASE", nil, false},
		"zero limit":       {cardID, "2026-11-15", 0, "INCREASE", nil, false},
		"negative limit":   {cardID, "2026-11-15", -100, "INCREASE", nil, false},
		"invalid date":     {cardID, "2026-02-30", 18000000, "INCREASE", nil, false},
		"invalid reason":   {cardID, "2026-11-15", 18000000, "PROMO", nil, false},
		"blank notes":      {cardID, "2026-11-15", 18000000, "INCREASE", "   ", false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := db.ExecContext(ctx,
				`INSERT INTO credit_limit_events (card_account_id, effective_date, limit_minor, reason, notes)
				 VALUES (?, ?, ?, ?, ?)`,
				tc.cardID, tc.date, tc.limit, tc.reason, tc.notes)
			if tc.accepted && err != nil {
				t.Fatalf("refused valid limit event: %v", err)
			}
			if !tc.accepted && err == nil {
				t.Fatal("accepted invalid limit event")
			}
		})
	}
}
