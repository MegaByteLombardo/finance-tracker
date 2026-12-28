package analytics

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/database"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
	"github.com/MegaByteLombardo/finance-tracker/internal/money"
)

// CategoryTransaction is one INCOME, EXPENSE, or REFUND transaction inside a
// category drill-down, carrying both its original amount and its exact base
// currency valuation at its own effective date (TD-068).
type CategoryTransaction struct {
	TransactionID     int64
	Type              ledger.TransactionType // INCOME, EXPENSE, or REFUND
	Date              time.Time
	Description       *string
	CategoryID        int64
	CategoryName      string
	AccountID         int64
	AccountName       string
	PaymentMethodName *string

	CurrencyCode    string
	MinorUnit       int
	AmountMinor     int64 // signed as stored: INCOME & REFUND positive, EXPENSE negative
	AmountFormatted string

	// BaseMinor is the exact contribution to the category total in the base
	// currency (positive for INCOME and EXPENSE, negative for REFUND so it
	// reduces spending — TD-090), rounded half to even. Meaningful when Valued.
	BaseMinor     int64
	BaseFormatted string
	Valued        bool
}

// CategoryDrilldown is the exact list of transactions behind one category's
// cash-flow figure (or the "Otras categorías" aggregate) over a period, valued
// at each transaction's own day's rate.
type CategoryDrilldown struct {
	CategoryID       int64
	CategoryName     string
	FlowType         ledger.TransactionType // INCOME or EXPENSE
	Other            bool
	Period           Period
	BaseCurrencyCode string
	BaseMinorUnit    int

	Transactions  []CategoryTransaction
	Count         int
	UnvaluedCount int
	Complete      bool

	// TotalMinor is the rounded sum of exact valued contributions, matching
	// buildCashFlow's rule: sum big.Rat first, round half-to-even once.
	TotalMinor     int64
	TotalFormatted string
}

// CategoryTransactions returns the exact transactions behind categoryID for
// flowType (INCOME or EXPENSE) over period, valued at each transaction's own
// effective date.
func (s *Service) CategoryTransactions(
	ctx context.Context, categoryID int64, flowType ledger.TransactionType, period Period,
) (CategoryDrilldown, error) {
	if categoryID <= 0 {
		return CategoryDrilldown{}, fmt.Errorf("%w: category id must be positive, got %d", ledger.ErrInvalidInput, categoryID)
	}
	if flowType != ledger.Income && flowType != ledger.Expense {
		return CategoryDrilldown{}, fmt.Errorf("%w: category drill-down accepts %s or %s, got %q", ledger.ErrInvalidInput, ledger.Income, ledger.Expense, flowType)
	}
	if period.To.Before(period.From) {
		return CategoryDrilldown{}, fmt.Errorf("%w: the period ends on %s, before it starts on %s",
			ledger.ErrInvalidInput, database.FormatDate(period.To), database.FormatDate(period.From))
	}

	snapshot, err := s.valuation.Load(ctx, period.To)
	if err != nil {
		return CategoryDrilldown{}, err
	}
	items, err := s.ledger.ListCategoryTransactions(ctx, categoryID, flowType, period.From, period.To)
	if err != nil {
		return CategoryDrilldown{}, fmt.Errorf("reading category %d transactions: %w", categoryID, err)
	}
	base := snapshot.Base()
	out, err := buildCategoryDrilldown(categoryID, "", flowType, false, period, items,
		converter(snapshot.ConvertToBaseExact), base.Code, base.MinorUnit)
	if err != nil {
		return CategoryDrilldown{}, err
	}
	if len(items) > 0 && items[0].CategoryName != "" {
		out.CategoryName = items[0].CategoryName
	}
	return out, nil
}

// OtherCategoryTransactions returns the exact transactions behind the
// dashboard's "Otras categorías" aggregate (every category not in
// excludeCategoryIDs) for flowType over period, valued at each transaction's
// own effective date.
func (s *Service) OtherCategoryTransactions(
	ctx context.Context, excludeCategoryIDs []int64, flowType ledger.TransactionType, period Period,
) (CategoryDrilldown, error) {
	if flowType != ledger.Income && flowType != ledger.Expense {
		return CategoryDrilldown{}, fmt.Errorf("%w: category drill-down accepts %s or %s, got %q", ledger.ErrInvalidInput, ledger.Income, ledger.Expense, flowType)
	}
	if period.To.Before(period.From) {
		return CategoryDrilldown{}, fmt.Errorf("%w: the period ends on %s, before it starts on %s",
			ledger.ErrInvalidInput, database.FormatDate(period.To), database.FormatDate(period.From))
	}

	snapshot, err := s.valuation.Load(ctx, period.To)
	if err != nil {
		return CategoryDrilldown{}, err
	}
	items, err := s.ledger.ListFlowTransactionsExcluding(ctx, flowType, excludeCategoryIDs, period.From, period.To)
	if err != nil {
		return CategoryDrilldown{}, fmt.Errorf("reading other category transactions: %w", err)
	}
	base := snapshot.Base()
	return buildCategoryDrilldown(0, "Otras categorías", flowType, true, period, items,
		converter(snapshot.ConvertToBaseExact), base.Code, base.MinorUnit)
}

func buildCategoryDrilldown(
	categoryID int64,
	categoryName string,
	flowType ledger.TransactionType,
	other bool,
	period Period,
	items []ledger.CategoryFlowItem,
	convert converter,
	baseCode string,
	baseMinorUnit int,
) (CategoryDrilldown, error) {
	out := CategoryDrilldown{
		CategoryID:       categoryID,
		CategoryName:     categoryName,
		FlowType:         flowType,
		Other:            other,
		Period:           period,
		BaseCurrencyCode: baseCode,
		BaseMinorUnit:    baseMinorUnit,
		Transactions:     make([]CategoryTransaction, 0, len(items)),
		Complete:         true,
	}

	totalExact := new(big.Rat)
	for _, item := range items {
		// Contribution magnitude matches buildCashFlow:
		// INCOME is positive; EXPENSE is negative-of-stored (so EXPENSE > 0,
		// REFUND < 0, reducing spending — TD-090).
		var magnitude int64
		switch flowType {
		case ledger.Income:
			if item.Type != ledger.Income {
				return CategoryDrilldown{}, fmt.Errorf("unexpected %s transaction in %s drill-down", item.Type, flowType)
			}
			magnitude = item.AmountMinor
		case ledger.Expense:
			if item.Type != ledger.Expense && item.Type != ledger.Refund {
				return CategoryDrilldown{}, fmt.Errorf("unexpected %s transaction in %s drill-down", item.Type, flowType)
			}
			magnitude = -item.AmountMinor
		default:
			return CategoryDrilldown{}, fmt.Errorf("%w: unsupported flow type %q", ledger.ErrInvalidInput, flowType)
		}

		catName := item.CategoryName
		if catName == "" {
			catName = uncategorised
		}

		row := CategoryTransaction{
			TransactionID:     item.TransactionID,
			Type:              item.Type,
			Date:              item.Date,
			Description:       item.Description,
			CategoryID:        item.CategoryID,
			CategoryName:      catName,
			AccountID:         item.AccountID,
			AccountName:       item.AccountName,
			PaymentMethodName: item.PaymentMethodName,
			CurrencyCode:      item.CurrencyCode,
			MinorUnit:         item.MinorUnit,
			AmountMinor:       item.AmountMinor,
			AmountFormatted:   money.Format(item.AmountMinor, item.MinorUnit),
		}

		exact, ok, err := convert(magnitude, item.CurrencyCode, item.Date)
		if err != nil {
			return CategoryDrilldown{}, err
		}
		if !ok {
			out.Complete = false
			out.UnvaluedCount++
		} else {
			totalExact.Add(totalExact, exact)
			rounded, rerr := money.RoundHalfEven(exact)
			if rerr != nil {
				return CategoryDrilldown{}, fmt.Errorf("rounding transaction %d: %w", item.TransactionID, rerr)
			}
			row.Valued = true
			row.BaseMinor = rounded
			row.BaseFormatted = money.Format(rounded, baseMinorUnit)
		}

		out.Transactions = append(out.Transactions, row)
		out.Count++
	}

	totalMinor, err := money.RoundHalfEven(totalExact)
	if err != nil {
		return CategoryDrilldown{}, fmt.Errorf("rounding category total: %w", err)
	}
	out.TotalMinor = totalMinor
	out.TotalFormatted = money.Format(totalMinor, baseMinorUnit)
	return out, nil
}
