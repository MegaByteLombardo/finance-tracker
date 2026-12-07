package ledger_test

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/account"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
)

func (w *world) newCardAccount(t *testing.T, name string) int64 {
	t.Helper()
	var id int64
	err := w.inTx(t, func(exec *sql.Tx) error {
		acct, err := account.CreateTx(t.Context(), exec, account.CreateInput{
			Name: name, Type: account.CreditCard, CurrencyCode: "VES",
		})
		if err != nil {
			return err
		}
		id = acct.ID
		return nil
	})
	if err != nil {
		t.Fatalf("creating card account: %v", err)
	}
	return id
}

func (w *world) indexAdjustment(t *testing.T, in ledger.RecordIndexAdjustmentInput) (ledger.TransactionView, error) {
	t.Helper()
	var view ledger.TransactionView
	err := w.inTx(t, func(exec *sql.Tx) error {
		var err error
		view, err = ledger.RecordIndexAdjustmentTx(t.Context(), exec, in)
		return err
	})
	return view, err
}

func (w *world) updateIndexAdjustment(t *testing.T, id int64, in ledger.UpdateIndexAdjustmentInput) (ledger.TransactionView, error) {
	t.Helper()
	var view ledger.TransactionView
	err := w.inTx(t, func(exec *sql.Tx) error {
		var err error
		view, err = ledger.UpdateIndexAdjustmentTx(t.Context(), exec, id, in)
		return err
	})
	return view, err
}

func TestIndexAdjustmentMovesBalanceWithoutEnteringCashFlow(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	card := w.newCardAccount(t, "Plaza UVC")
	w.purchase(t, card, "1700.00", "2026-10-01")

	desc := "Ajuste UVC noviembre"
	adj, err := w.indexAdjustment(t, ledger.RecordIndexAdjustmentInput{
		AccountID: card, Amount: "-100.00", Description: &desc, EffectiveDate: "2026-11-01",
	})
	if err != nil {
		t.Fatalf("recording index adjustment: %v", err)
	}
	if adj.Type != ledger.IndexAdjustment || adj.AmountMinor != -10000 {
		t.Fatalf("got (%s, %d), want (INDEX_ADJUSTMENT, -10000)", adj.Type, adj.AmountMinor)
	}
	if adj.CategoryID != nil || adj.PaymentMethodID != nil {
		t.Errorf("index adjustment must have nil category and method, got (%v, %v)", adj.CategoryID, adj.PaymentMethodID)
	}

	// Downward adjustment is also valid.
	if _, err := w.indexAdjustment(t, ledger.RecordIndexAdjustmentInput{
		AccountID: card, Amount: "20.00", EffectiveDate: "2026-11-02",
	}); err != nil {
		t.Fatalf("recording downward index adjustment: %v", err)
	}

	// Net balance = -1700 - 100 + 20 = -1780.00.
	bal, err := w.ledger.GetAccountBalance(t.Context(), card)
	if err != nil {
		t.Fatalf("reading balance: %v", err)
	}
	if bal.BalanceMinor != -178000 {
		t.Errorf("balance = %d, want -178000", bal.BalanceMinor)
	}

	// Cash flow in November must have ZERO rows (the adjustment is not spending).
	flows, err := w.ledger.ListFlows(t.Context(),
		time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("listing flows: %v", err)
	}
	if len(flows) != 0 {
		t.Errorf("cash flow included index adjustments: %+v", flows)
	}
}

func TestIndexAdjustmentGuardsAndUpdate(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	card := w.newCardAccount(t, "Plaza UVC")

	// Refused on an asset account.
	if _, err := w.indexAdjustment(t, ledger.RecordIndexAdjustmentInput{
		AccountID: w.usdAccount, Amount: "-50.00", EffectiveDate: "2026-11-01",
	}); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Errorf("asset account error = %v, want ErrInvalidInput", err)
	}

	// Refused when amount is zero.
	if _, err := w.indexAdjustment(t, ledger.RecordIndexAdjustmentInput{
		AccountID: card, Amount: "0.00", EffectiveDate: "2026-11-01",
	}); !errors.Is(err, ledger.ErrInvalidAmount) {
		t.Errorf("zero amount error = %v, want ErrInvalidAmount", err)
	}

	adj, err := w.indexAdjustment(t, ledger.RecordIndexAdjustmentInput{
		AccountID: card, Amount: "-100.00", EffectiveDate: "2026-11-01",
	})
	if err != nil {
		t.Fatalf("recording adjustment: %v", err)
	}

	// Generic UpdateTransaction refuses it.
	if _, err := w.ledger.UpdateTransaction(t.Context(), adj.ID, ledger.UpdateTransactionInput{
		AccountID: card, Type: ledger.Expense, CategoryID: w.food, PaymentMethodID: methodPOS,
		Amount: "100.00", EffectiveDate: "2026-11-01",
	}); !errors.Is(err, ledger.ErrTypeChangeNotAllowed) {
		t.Errorf("UpdateTransaction error = %v, want ErrTypeChangeNotAllowed", err)
	}

	// UpdateIndexAdjustmentTx updates it cleanly.
	updated, err := w.updateIndexAdjustment(t, adj.ID, ledger.UpdateIndexAdjustmentInput{
		Amount: "-150.00", EffectiveDate: "2026-11-03",
	})
	if err != nil {
		t.Fatalf("updating adjustment: %v", err)
	}
	if updated.AmountMinor != -15000 || updated.EffectiveDate.Format("2006-01-02") != "2026-11-03" {
		t.Errorf("unexpected updated view: %+v", updated)
	}

	// UpdateIndexAdjustmentTx refuses an expense.
	expID := w.purchase(t, card, "50.00", "2026-11-01")
	if _, err := w.updateIndexAdjustment(t, expID, ledger.UpdateIndexAdjustmentInput{
		Amount: "-50.00", EffectiveDate: "2026-11-01",
	}); !errors.Is(err, ledger.ErrTypeChangeNotAllowed) {
		t.Errorf("updating expense as adjustment error = %v, want ErrTypeChangeNotAllowed", err)
	}
}
