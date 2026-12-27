package ledger_test

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/account"
	"github.com/MegaByteLombardo/finance-tracker/internal/category"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
)

func TestListCategoryTransactionsFiltersAndOrdersStrictly(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	ctx := t.Context()

	// Create a second USD account, a VES account, and a second expense category.
	usd2, err := w.accounts.Create(ctx, account.CreateInput{Name: "USD Cash", Type: account.Cash, CurrencyCode: "USD"})
	if err != nil {
		t.Fatalf("creating second USD account: %v", err)
	}
	vesAccount := w.newAccount(t, "Banesco VES", "VES")
	rent := w.newCategory(t, "Alquiler", category.Expense)
	card := w.newCardAccount(t, "Card UVC")

	// Opening balance on boundary date — must be excluded.
	if _, err := w.ledger.RecordOpeningBalance(ctx, ledger.RecordOpeningBalanceInput{
		AccountID: w.usdAccount, Amount: "500.00", EffectiveDate: "2026-09-01",
	}); err != nil {
		t.Fatalf("opening balance: %v", err)
	}

	// Expenses & refund inside [2026-09-01, 2026-09-30] under w.food.
	foodBefore := w.purchase(t, w.usdAccount, "10.00", "2026-08-31")
	foodStart := w.purchase(t, w.usdAccount, "25.00", "2026-09-01")
	foodMid1 := w.purchase(t, w.usdAccount, "40.00", "2026-09-15")
	foodMid2 := w.purchase(t, w.usdAccount, "15.00", "2026-09-15")
	foodEndRefund, err := w.refund(t, ledger.RecordRefundInput{
		AccountID: w.usdAccount, CategoryID: w.food, Amount: "12.00",
		PaymentMethodID: methodPOS, EffectiveDate: "2026-09-30",
	})
	if err != nil {
		t.Fatalf("recording refund: %v", err)
	}
	foodAfter := w.purchase(t, w.usdAccount, "99.00", "2026-10-01")

	// Expense in a different category — must be excluded from w.food.
	otherExp, err := w.ledger.RecordExpense(ctx, ledger.RecordExpenseInput{
		AccountID: w.usdAccount, CategoryID: rent, Amount: "100.00",
		PaymentMethodID: methodPOS, EffectiveDate: "2026-09-10",
	})
	if err != nil {
		t.Fatalf("recording rent expense: %v", err)
	}

	// Income inside period.
	inc1, err := w.ledger.RecordIncome(ctx, ledger.RecordIncomeInput{
		AccountID: w.usdAccount, CategoryID: w.salary, Amount: "1000.00",
		PaymentMethodID: methodPOS, EffectiveDate: "2026-09-05",
	})
	if err != nil {
		t.Fatalf("recording income 1: %v", err)
	}
	inc2, err := w.ledger.RecordIncome(ctx, ledger.RecordIncomeInput{
		AccountID: w.usdAccount, CategoryID: w.salary, Amount: "500.00",
		PaymentMethodID: methodPOS, EffectiveDate: "2026-09-20",
	})
	if err != nil {
		t.Fatalf("recording income 2: %v", err)
	}

	// Transfer, FX_EXCHANGE, and INDEX_ADJUSTMENT inside period — all excluded.
	if _, err := w.ledger.RecordTransfer(ctx, ledger.RecordTransferInput{
		SourceAccountID: w.usdAccount, DestinationAccountID: usd2.ID,
		Amount: "50.00", EffectiveDate: "2026-09-12",
	}); err != nil {
		t.Fatalf("recording transfer: %v", err)
	}
	if _, err := w.ledger.RecordExchange(ctx, ledger.RecordExchangeInput{
		SourceAccountID: w.usdAccount, SourceAmount: "10.00",
		DestinationAccountID: vesAccount, DestinationAmount: "800.00",
		EffectiveDate: "2026-09-13",
	}); err != nil {
		t.Fatalf("recording exchange: %v", err)
	}
	if err := w.inTx(t, func(exec *sql.Tx) error {
		_, aerr := ledger.RecordIndexAdjustmentTx(ctx, exec, ledger.RecordIndexAdjustmentInput{
			AccountID: card, Amount: "-50.00", EffectiveDate: "2026-09-14",
		})
		return aerr
	}); err != nil {
		t.Fatalf("recording index adjustment: %v", err)
	}

	from := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)

	// EXPENSE returns EXPENSE + REFUND, inclusive bounds, ordered effective_date DESC, id DESC.
	gotExp, err := w.ledger.ListCategoryTransactions(ctx, w.food, ledger.Expense, from, to)
	if err != nil {
		t.Fatalf("ListCategoryTransactions(EXPENSE): %v", err)
	}
	wantExpIDs := []int64{foodEndRefund.ID, foodMid2, foodMid1, foodStart}
	if len(gotExp) != len(wantExpIDs) {
		t.Fatalf("got %d expense rows (%+v), want %d", len(gotExp), gotExp, len(wantExpIDs))
	}
	for i, wantID := range wantExpIDs {
		if gotExp[i].TransactionID != wantID {
			t.Errorf("row %d id = %d, want %d", i, gotExp[i].TransactionID, wantID)
		}
		if gotExp[i].TransactionID == foodBefore || gotExp[i].TransactionID == foodAfter || gotExp[i].TransactionID == otherExp.ID {
			t.Errorf("row %d unexpectedly included tx %d", i, gotExp[i].TransactionID)
		}
	}
	if gotExp[0].Type != ledger.Refund || gotExp[0].AmountMinor != 1200 {
		t.Errorf("refund row = (%s, %d), want (REFUND, 1200)", gotExp[0].Type, gotExp[0].AmountMinor)
	}
	if gotExp[1].Type != ledger.Expense || gotExp[1].AmountMinor != -1500 {
		t.Errorf("expense row = (%s, %d), want (EXPENSE, -1500)", gotExp[1].Type, gotExp[1].AmountMinor)
	}
	if gotExp[0].PaymentMethodName == nil || *gotExp[0].PaymentMethodName == "" {
		t.Error("expected payment method name to be populated")
	}

	// INCOME returns INCOME only.
	gotInc, err := w.ledger.ListCategoryTransactions(ctx, w.salary, ledger.Income, from, to)
	if err != nil {
		t.Fatalf("ListCategoryTransactions(INCOME): %v", err)
	}
	wantIncIDs := []int64{inc2.ID, inc1.ID}
	if len(gotInc) != len(wantIncIDs) {
		t.Fatalf("got %d income rows, want %d", len(gotInc), len(wantIncIDs))
	}
	for i, wantID := range wantIncIDs {
		if gotInc[i].TransactionID != wantID || gotInc[i].Type != ledger.Income {
			t.Errorf("income row %d = (%d, %s), want (%d, INCOME)", i, gotInc[i].TransactionID, gotInc[i].Type, wantID)
		}
	}

	// Excluding w.food leaves only otherExp.
	gotOther, err := w.ledger.ListFlowTransactionsExcluding(ctx, ledger.Expense, []int64{w.food}, from, to)
	if err != nil {
		t.Fatalf("ListFlowTransactionsExcluding: %v", err)
	}
	if len(gotOther) != 1 || gotOther[0].TransactionID != otherExp.ID {
		t.Fatalf("got other rows %+v, want [%d]", gotOther, otherExp.ID)
	}

	// Invalid inputs return ErrInvalidInput.
	if _, err := w.ledger.ListCategoryTransactions(ctx, 0, ledger.Expense, from, to); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Errorf("categoryID=0: err = %v, want ErrInvalidInput", err)
	}
	if _, err := w.ledger.ListCategoryTransactions(ctx, w.food, ledger.Transfer, from, to); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Errorf("type=TRANSFER: err = %v, want ErrInvalidInput", err)
	}
	if _, err := w.ledger.ListCategoryTransactions(ctx, w.food, ledger.Expense, to, from); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Errorf("to<from: err = %v, want ErrInvalidInput", err)
	}
}
