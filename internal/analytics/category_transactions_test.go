package analytics_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/account"
	"github.com/MegaByteLombardo/finance-tracker/internal/analytics"
	"github.com/MegaByteLombardo/finance-tracker/internal/category"
	"github.com/MegaByteLombardo/finance-tracker/internal/currency"
	"github.com/MegaByteLombardo/finance-tracker/internal/database"
	"github.com/MegaByteLombardo/finance-tracker/internal/dbtest"
	"github.com/MegaByteLombardo/finance-tracker/internal/fx"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
	"github.com/MegaByteLombardo/finance-tracker/internal/money"
	"github.com/MegaByteLombardo/finance-tracker/internal/settings"
	"github.com/MegaByteLombardo/finance-tracker/internal/valuation"
)

func TestCategoryDrilldownMatchesCashFlowExactWithRefundsAndUnvalued(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db := dbtest.New(t)
	acctSvc := account.NewService(db)
	catSvc := category.NewService(db)
	ledgerSvc := ledger.NewService(db)
	rateRepo := fx.NewRepository(db)
	rateSvc := fx.NewService(db, nil, slog.New(slog.DiscardHandler))
	valSvc := valuation.NewService(ledgerSvc, rateSvc, settings.NewService(db), currency.NewService(db))
	now := func() time.Time { return mustDate(t, "2026-10-05").Add(16 * time.Hour) }
	analyticsSvc := analytics.NewService(valSvc, ledgerSvc, now)

	mustAcct := func(name, code string) int64 {
		a, err := acctSvc.Create(ctx, account.CreateInput{Name: name, Type: account.Cash, CurrencyCode: code})
		if err != nil {
			t.Fatalf("creating account %q: %v", name, err)
		}
		return a.ID
	}
	mustCat := func(name string, kind category.Type) int64 {
		c, err := catSvc.Create(ctx, category.CreateInput{Name: name, Type: kind})
		if err != nil {
			t.Fatalf("creating category %q: %v", name, err)
		}
		return c.ID
	}
	setRate := func(base, quote, rateStr, on string) {
		nowTime := database.Now()
		if _, err := rateRepo.Insert(ctx, fx.Rate{
			BaseCurrencyCode: base, QuoteCurrencyCode: quote,
			EffectiveDate: mustDate(t, on), Value: money.MustParseDecimal(rateStr),
			Source: fx.SourceManual, IsActive: true,
			FetchedAt: nil, CreatedAt: nowTime, UpdatedAt: nowTime,
		}); err != nil {
			t.Fatalf("inserting rate: %v", err)
		}
	}

	usd := mustAcct("USD Bank", "USD")
	ves := mustAcct("VES Bank", "VES")
	food := mustCat("Comida", category.Expense)
	rent := mustCat("Alquiler", category.Expense)
	salary := mustCat("Salario", category.Income)

	// 1 USD = 3 VES starting Sep 10 (creates repeating 1/3 fractions).
	// No rate on Sep 05 -> VES expense on Sep 05 must be unvalued.
	setRate("USD", "VES", "3", "2026-09-10")

	// Two VES expenses of 1.00 VES on Sep 10: individually 0.33 USD, summed exactly 0.67 USD.
	for i := 0; i < 2; i++ {
		if _, err := ledgerSvc.RecordExpense(ctx, ledger.RecordExpenseInput{
			AccountID: ves, CategoryID: food, Amount: "1.00", PaymentMethodID: methodCash, EffectiveDate: "2026-09-10",
		}); err != nil {
			t.Fatalf("expense ves: %v", err)
		}
	}
	// USD expense of 10.00 on Sep 12 and REFUND of 2.50 USD on Sep 14 (reduces spending!).
	if _, err := ledgerSvc.RecordExpense(ctx, ledger.RecordExpenseInput{
		AccountID: usd, CategoryID: food, Amount: "10.00", PaymentMethodID: methodCash, EffectiveDate: "2026-09-12",
	}); err != nil {
		t.Fatalf("expense usd: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := ledger.RecordRefundTx(ctx, tx, ledger.RecordRefundInput{
		AccountID: usd, CategoryID: food, Amount: "2.50", PaymentMethodID: methodCash, EffectiveDate: "2026-09-14",
	}); err != nil {
		t.Fatalf("RecordRefundTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit refund: %v", err)
	}
	// Unvalued VES expense on Sep 05 (before any rate exists).
	if _, err := ledgerSvc.RecordExpense(ctx, ledger.RecordExpenseInput{
		AccountID: ves, CategoryID: food, Amount: "50.00", PaymentMethodID: methodCash, EffectiveDate: "2026-09-05",
	}); err != nil {
		t.Fatalf("unvalued expense: %v", err)
	}
	// Second category for "Otras categorías" test.
	if _, err := ledgerSvc.RecordExpense(ctx, ledger.RecordExpenseInput{
		AccountID: usd, CategoryID: rent, Amount: "200.00", PaymentMethodID: methodCash, EffectiveDate: "2026-09-15",
	}); err != nil {
		t.Fatalf("rent expense: %v", err)
	}
	// Income.
	if _, err := ledgerSvc.RecordIncome(ctx, ledger.RecordIncomeInput{
		AccountID: usd, CategoryID: salary, Amount: "500.00", PaymentMethodID: methodCash, EffectiveDate: "2026-09-10",
	}); err != nil {
		t.Fatalf("salary income: %v", err)
	}

	period := analytics.Period{From: mustDate(t, "2026-09-01"), To: mustDate(t, "2026-09-30")}

	cf, err := analyticsSvc.CashFlow(ctx, period)
	if err != nil {
		t.Fatalf("CashFlow: %v", err)
	}
	var wantFoodMinor int64
	for _, c := range cf.ExpenseCategories {
		if c.CategoryID == food {
			wantFoodMinor = c.AmountMinor
		}
	}

	drill, err := analyticsSvc.CategoryTransactions(ctx, food, ledger.Expense, period)
	if err != nil {
		t.Fatalf("CategoryTransactions(food): %v", err)
	}
	if drill.Count != 5 {
		t.Fatalf("count = %d, want 5", drill.Count)
	}
	if drill.UnvaluedCount != 1 || drill.Complete {
		t.Fatalf("unvalued = %d complete = %v, want 1 and false", drill.UnvaluedCount, drill.Complete)
	}
	// Exact sum: 10.00 - 2.50 + round(200/3 cents) = 750 + 67 = 817, matching CashFlow exactly!
	if drill.TotalMinor != wantFoodMinor || drill.TotalMinor != 817 {
		t.Errorf("drill total = %d, cashflow = %d, want 817", drill.TotalMinor, wantFoodMinor)
	}

	unvaluedRows := 0
	refundRows := 0
	for _, row := range drill.Transactions {
		if !row.Valued {
			unvaluedRows++
			if row.CurrencyCode != "VES" || row.AmountMinor != -5000 {
				t.Errorf("unexpected unvalued row: %+v", row)
			}
		}
		if row.Type == ledger.Refund {
			refundRows++
			if !row.Valued || row.BaseMinor != -250 || row.AmountMinor != 250 {
				t.Errorf("refund row = %+v, want valued base=-250 orig=+250", row)
			}
		}
	}
	if unvaluedRows != 1 || refundRows != 1 {
		t.Errorf("unvalued=%d refund=%d, want 1 and 1", unvaluedRows, refundRows)
	}

	other, err := analyticsSvc.OtherCategoryTransactions(ctx, []int64{food}, ledger.Expense, period)
	if err != nil {
		t.Fatalf("OtherCategoryTransactions: %v", err)
	}
	if !other.Other || other.Count != 1 || other.TotalMinor != 20000 {
		t.Errorf("other = %+v, want count=1 total=20000", other)
	}

	incDrill, err := analyticsSvc.CategoryTransactions(ctx, salary, ledger.Income, period)
	if err != nil {
		t.Fatalf("CategoryTransactions(salary): %v", err)
	}
	if incDrill.Count != 1 || incDrill.TotalMinor != 50000 {
		t.Errorf("income drill = %+v, want count=1 total=50000", incDrill)
	}
}
