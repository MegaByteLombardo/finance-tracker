package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/account"
	"github.com/MegaByteLombardo/finance-tracker/internal/creditcard"
	"github.com/MegaByteLombardo/finance-tracker/internal/currency"
	"github.com/MegaByteLombardo/finance-tracker/internal/database"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
	"github.com/MegaByteLombardo/finance-tracker/internal/money"
	"github.com/MegaByteLombardo/finance-tracker/internal/savings"
)

// M8.1 and M8.2: credit cards. Each workflow below writes to the ledger and to the card
// domain -- or to the ledger and its request log -- and commits both or neither.
//
// Every one of them takes a request key the form rendered (TD-095). The first
// submission records what it produced under that key; a second one finds it and
// returns the same result, writing nothing. The lookup happens inside the
// transaction that would write, which holds the write lock from BEGIN (TD-075).

// OpenCreditCardInput is the input to Service.OpenCreditCard.
type OpenCreditCardInput struct {
	RequestKey string

	// The account: a name, an institution and a currency, exactly as any other
	// account has them. Its type is CREDIT_CARD by construction.
	Name         string
	Institution  *string
	CurrencyCode string

	// Terms are the issuer's.
	Terms creditcard.TermsInput

	// OpeningDebt is what was owed on the card before this application knew
	// about it, as a POSITIVE decimal string ("1250.00"), recorded as a
	// negative opening balance. nil, blank or zero means nothing was owed.
	OpeningDebt     *string
	OpeningDebtDate string
}

// OpenCreditCardResult is what OpenCreditCard produced.
type OpenCreditCardResult struct {
	Account account.Account
	Card    creditcard.Card

	// OpeningBalance is nil when no previous debt was recorded.
	OpeningBalance *ledger.TransactionView
}

// OpenCreditCard opens a card -- the account, its terms and any previous debt --
// in one transaction, or nothing.
func (s *Service) OpenCreditCard(ctx context.Context, in OpenCreditCardInput) (OpenCreditCardResult, error) {
	var result OpenCreditCardResult
	err := s.inTx(ctx, "opening a credit card", func(exec database.DBTX) error {
		request, replay, err := s.replay(ctx, exec, in.RequestKey)
		if err != nil {
			return err
		}
		if replay {
			if request.AccountID == nil {
				return fmt.Errorf("%w: it was used for something other than opening a card", ledger.ErrInvalidRequestKey)
			}
			return s.readOpenedCard(ctx, exec, request, &result)
		}

		debt, err := openingDebt(in.OpeningDebt)
		if err != nil {
			return err
		}
		if result.Account, err = account.CreateTx(ctx, exec, account.CreateInput{
			Name:         in.Name,
			Type:         account.CreditCard,
			CurrencyCode: in.CurrencyCode,
			Institution:  in.Institution,
		}); err != nil {
			return err
		}
		if result.Card, err = creditcard.CreateTx(ctx, exec, result.Account.ID, in.Terms); err != nil {
			return err
		}
		if debt != "" {
			if result.OpeningBalance, err = ledger.RecordOpeningBalanceTx(ctx, exec, ledger.RecordOpeningBalanceInput{
				AccountID:     result.Account.ID,
				Amount:        debt,
				EffectiveDate: in.OpeningDebtDate,
			}); err != nil {
				return err
			}
		}

		record := ledger.Request{Key: in.RequestKey, AccountID: &result.Account.ID}
		if result.OpeningBalance != nil {
			record.TransactionID = &result.OpeningBalance.ID
		}
		return ledger.RecordRequestTx(ctx, exec, record)
	})
	if err != nil {
		return OpenCreditCardResult{}, err
	}
	return result, nil
}

func (s *Service) readOpenedCard(ctx context.Context, exec database.DBTX, request ledger.Request, result *OpenCreditCardResult) error {
	var err error
	if result.Account, err = account.NewRepository(exec).Get(ctx, *request.AccountID); err != nil {
		return err
	}
	if result.Card, err = creditcard.NewRepository(exec).Get(ctx, *request.AccountID); err != nil {
		return err
	}
	if request.TransactionID != nil {
		view, err := ledger.NewRepository(exec).GetView(ctx, *request.TransactionID)
		if err != nil {
			return err
		}
		result.OpeningBalance = &view
	}
	return nil
}

// openingDebt turns the debt a user typed into the opening balance the ledger
// records: "1250.00" owed is a balance of "-1250.00".
//
// The sign belongs to the operation, as everywhere in the ledger. A signed
// value is refused rather than reinterpreted: a user who typed "-1250" may have
// meant a credit balance, and guessing would record the opposite of the truth.
// The amount itself is read by the ledger, at the card currency's scale.
func openingDebt(raw *string) (string, error) {
	amount := openingAmount(raw)
	if amount == "" {
		return "", nil
	}
	if strings.HasPrefix(amount, "-") || strings.HasPrefix(amount, "+") {
		return "", fmt.Errorf("%w: the previous debt is entered as a positive amount", ledger.ErrInvalidAmount)
	}
	return "-" + amount, nil
}

// RecordCardPurchase records a purchase with a card: an EXPENSE whose one
// movement lowers the card's balance (I3: no asset is touched). It is exactly
// what the ledger's RecordExpense records; what this adds is the check that the
// account IS a card, and the request key.
func (s *Service) RecordCardPurchase(ctx context.Context, requestKey string, in ledger.RecordExpenseInput) (ledger.TransactionView, error) {
	return s.recordOnce(ctx, "recording a card purchase", requestKey, func(exec database.DBTX) (ledger.TransactionView, error) {
		if _, err := creditcard.RequireCardTx(ctx, exec, in.AccountID); err != nil {
			return ledger.TransactionView{}, err
		}
		return ledger.RecordExpenseTx(ctx, exec, in)
	})
}

// RecordCardCharge records interest, a fee or a penalty the issuer charged: an
// EXPENSE on the card, marked with its kind in the same transaction.
func (s *Service) RecordCardCharge(
	ctx context.Context, requestKey string, kind creditcard.ChargeKind, in ledger.RecordExpenseInput,
) (ledger.TransactionView, error) {
	return s.recordOnce(ctx, "recording a card charge", requestKey, func(exec database.DBTX) (ledger.TransactionView, error) {
		if _, err := creditcard.RequireCardTx(ctx, exec, in.AccountID); err != nil {
			return ledger.TransactionView{}, err
		}
		view, err := ledger.RecordExpenseTx(ctx, exec, in)
		if err != nil {
			return ledger.TransactionView{}, err
		}
		return view, creditcard.MarkChargeTx(ctx, exec, view.ID, kind)
	})
}

// UpdateCardCharge corrects a charge: the expense, and what it was charged as,
// together. It is the only edit a charge accepts (TD-045): the guard names the
// one shape it takes -- a transaction that is a charge -- and the result must
// still be an expense on a card.
func (s *Service) UpdateCardCharge(
	ctx context.Context, id int64, kind creditcard.ChargeKind, in ledger.UpdateTransactionInput,
) (ledger.TransactionView, error) {
	var view ledger.TransactionView
	err := s.inTx(ctx, "correcting a card charge", func(exec database.DBTX) error {
		isCharge, err := creditcard.IsChargeTx(ctx, exec, id)
		if err != nil {
			return err
		}
		if !isCharge {
			return fmt.Errorf("%w: transaction %d", creditcard.ErrNotACharge, id)
		}
		// A charge stays an expense: the type is not the caller's to change.
		in.Type = ledger.Expense
		if view, err = ledger.UpdateTransactionTx(ctx, exec, id, in); err != nil {
			return err
		}
		return creditcard.UpdateChargeTx(ctx, exec, id, kind)
	})
	if err != nil {
		return ledger.TransactionView{}, err
	}
	return view, nil
}

// RecordRefund records money given back for an expense, on any account: a card
// (it lowers the debt) or a bank account (it raises the balance). It is never
// income and never eligible for savings (TD-090, TD-094).
func (s *Service) RecordRefund(ctx context.Context, requestKey string, in ledger.RecordRefundInput) (ledger.TransactionView, error) {
	return s.recordOnce(ctx, "recording a refund", requestKey, func(exec database.DBTX) (ledger.TransactionView, error) {
		return ledger.RecordRefundTx(ctx, exec, in)
	})
}

// UpdateRefund corrects a refund and its link to the expense it gives back.
func (s *Service) UpdateRefund(ctx context.Context, id int64, in ledger.UpdateRefundInput) (ledger.TransactionView, error) {
	var view ledger.TransactionView
	err := s.inTx(ctx, "correcting a refund", func(exec database.DBTX) error {
		var err error
		view, err = ledger.UpdateRefundTx(ctx, exec, id, in)
		return err
	})
	if err != nil {
		return ledger.TransactionView{}, err
	}
	return view, nil
}

// recordOnce runs a recording workflow at most once per request key, in one
// transaction with the key's record.
func (s *Service) recordOnce(
	ctx context.Context, what, requestKey string, record func(exec database.DBTX) (ledger.TransactionView, error),
) (ledger.TransactionView, error) {
	var view ledger.TransactionView
	err := s.inTx(ctx, what, func(exec database.DBTX) error {
		request, replay, err := s.replay(ctx, exec, requestKey)
		if err != nil {
			return err
		}
		if replay {
			if request.TransactionID == nil {
				return fmt.Errorf("%w: it was used for something other than recording a transaction", ledger.ErrInvalidRequestKey)
			}
			view, err = ledger.NewRepository(exec).GetView(ctx, *request.TransactionID)
			return err
		}
		if view, err = record(exec); err != nil {
			return err
		}
		return ledger.RecordRequestTx(ctx, exec, ledger.Request{Key: requestKey, TransactionID: &view.ID})
	})
	if err != nil {
		return ledger.TransactionView{}, err
	}
	return view, nil
}

// replay validates a request key and returns what it already produced, if
// anything.
func (s *Service) replay(ctx context.Context, exec database.DBTX, key string) (ledger.Request, bool, error) {
	if err := ledger.ValidateRequestKey(key); err != nil {
		return ledger.Request{}, false, err
	}
	return ledger.ReplayedRequestTx(ctx, exec, key)
}

// RecordCardPaymentInput is the input to Service.RecordCardPayment.
type RecordCardPaymentInput struct {
	RequestKey string

	CardAccountID   int64
	SourceAccountID int64

	// Amount is what the card receives, a positive decimal string in the
	// card's currency.
	Amount string
	// SourceAmount is what left the source, in the source's currency. It is
	// read only when the two currencies differ, and is then required: an
	// exchange carries both amounts and derives its rate (TD-055).
	SourceAmount string

	Description   *string
	EffectiveDate string

	// Savings is what paying from a USD account does to the reservations on
	// it (D-12). Empty means nothing; its request key is the payment's.
	Savings savings.ExpensePlan
}

// RecordCardPayment records a payment of a card (TD-091): a TRANSFER from an
// account in the card's currency, an FX_EXCHANGE from one in another currency,
// with the card as the destination. In the same transaction it applies the
// savings plan the user chose for a USD source (D-12), and records the request
// key: a double submission returns the payment already recorded.
//
// The payment is never refused because of savings (TD-086). Without a plan it
// records as any transfer or exchange does, and if it leaves a USD account
// below what is reserved on it the fund reports it overallocated.
func (s *Service) RecordCardPayment(ctx context.Context, in RecordCardPaymentInput) (ledger.TransactionView, error) {
	return s.recordOnce(ctx, "recording a card payment", in.RequestKey, func(exec database.DBTX) (ledger.TransactionView, error) {
		card, err := creditcard.RequireCardTx(ctx, exec, in.CardAccountID)
		if err != nil {
			return ledger.TransactionView{}, err
		}
		source, err := account.NewRepository(exec).Get(ctx, in.SourceAccountID)
		switch {
		case errors.Is(err, account.ErrNotFound):
			return ledger.TransactionView{}, &ledger.AccountSideError{
				Side: ledger.SourceSide, AccountID: in.SourceAccountID, Err: ledger.ErrAccountNotFound,
			}
		case err != nil:
			return ledger.TransactionView{}, fmt.Errorf("looking up account %d: %w", in.SourceAccountID, err)
		}
		// A card is paid with money: from an asset. Paying one card from
		// another is a cash advance and a payment, two operations.
		if source.Type.Nature() != account.Asset {
			return ledger.TransactionView{}, fmt.Errorf("%w: a card is paid from an asset account, and %q is a %s",
				creditcard.ErrInvalidInput, source.Name, source.Type)
		}

		var view ledger.TransactionView
		if source.CurrencyCode == card.CurrencyCode {
			view, err = ledger.RecordTransferTx(ctx, exec, ledger.RecordTransferInput{
				SourceAccountID: source.ID, DestinationAccountID: card.ID, Amount: in.Amount,
				Description: in.Description, EffectiveDate: in.EffectiveDate,
			})
		} else {
			view, err = ledger.RecordExchangeTx(ctx, exec, ledger.RecordExchangeInput{
				SourceAccountID: source.ID, SourceAmount: in.SourceAmount,
				DestinationAccountID: card.ID, DestinationAmount: in.Amount,
				Description: in.Description, EffectiveDate: in.EffectiveDate,
			})
		}
		if err != nil {
			return ledger.TransactionView{}, err
		}
		plan := in.Savings
		plan.RequestKey = in.RequestKey
		return view, s.savings.ApplyCardPaymentPlanTx(ctx, exec, view.ID, plan)
	})
}

// IndexDebtMode controls how RecordIndexAdjustmentInput.DebtAmount is read.
type IndexDebtMode string

const (
	// IndexDebtNewTotal interprets DebtAmount as the bank's new total debt on
	// EffectiveDate; Go computes the delta against the ledger balance as of
	// that date.
	IndexDebtNewTotal IndexDebtMode = "NEW_DEBT"
	// IndexDebtDelta interprets DebtAmount as the signed change in debt
	// (positive raises debt, negative lowers it).
	IndexDebtDelta IndexDebtMode = "DELTA"
)

// RecordIndexAdjustmentInput is the input to Service.RecordIndexAdjustment.
type RecordIndexAdjustmentInput struct {
	RequestKey    string
	CardAccountID int64
	EffectiveDate string

	// NewLimit is optional: when provided, records a LimitIndexation event in
	// credit_limit_events and synchronizes credit_cards.credit_limit_minor.
	NewLimit *string

	// DebtMode and DebtAmount are optional: when DebtAmount is provided,
	// records an INDEX_ADJUSTMENT transaction on the card.
	DebtMode   IndexDebtMode
	DebtAmount *string

	Notes *string
}

// RecordIndexAdjustmentResult is what RecordIndexAdjustment produced.
type RecordIndexAdjustmentResult struct {
	Card        creditcard.Card
	LimitEvent  *creditcard.LimitEvent
	Transaction *ledger.TransactionView
}

// RecordIndexAdjustment records a manual UVC/devaluation adjustment of the
// limit, the debt balance, or both on an INDEXED credit card in one atomic
// transaction (M8.2+, TD-097, TD-098).
func (s *Service) RecordIndexAdjustment(ctx context.Context, in RecordIndexAdjustmentInput) (RecordIndexAdjustmentResult, error) {
	var result RecordIndexAdjustmentResult
	err := s.inTx(ctx, "recording an indexation adjustment", func(exec database.DBTX) error {
		request, replay, err := s.replay(ctx, exec, in.RequestKey)
		if err != nil {
			return err
		}
		if replay {
			if request.AccountID == nil {
				return fmt.Errorf("%w: it was used for something other than an index adjustment", ledger.ErrInvalidRequestKey)
			}
			return s.readIndexAdjustmentReplay(ctx, exec, request, &result)
		}

		acct, err := creditcard.RequireCardTx(ctx, exec, in.CardAccountID)
		if err != nil {
			return err
		}
		if !acct.IsActive {
			return fmt.Errorf("account %q: %w", acct.Name, ledger.ErrAccountInactive)
		}
		card, err := creditcard.NewRepository(exec).Get(ctx, acct.ID)
		if err != nil {
			return err
		}
		if card.Denomination != creditcard.Indexed {
			return creditcard.ErrNotIndexedCard
		}

		effStr := strings.TrimSpace(in.EffectiveDate)
		if effStr == "" {
			return fmt.Errorf("%w: an effective date is required, as YYYY-MM-DD", creditcard.ErrInvalidInput)
		}
		effDate, err := database.ParseDate(effStr)
		if err != nil {
			return fmt.Errorf("%w: effective date %q is not YYYY-MM-DD", creditcard.ErrInvalidInput, effStr)
		}

		newLimit := trimOptional(in.NewLimit)
		debtAmt := trimOptional(in.DebtAmount)
		if newLimit == nil && debtAmt == nil {
			return fmt.Errorf("%w: provide a new credit limit, a debt adjustment, or both", creditcard.ErrInvalidInput)
		}

		cur, err := currency.NewRepository(exec).Get(ctx, acct.CurrencyCode)
		if err != nil {
			return fmt.Errorf("looking up currency %q of card %d: %w", acct.CurrencyCode, acct.ID, err)
		}

		notes := trimOptional(in.Notes)
		if notes != nil && len([]rune(*notes)) > 255 {
			return fmt.Errorf("%w: notes must be at most 255 characters", creditcard.ErrInvalidInput)
		}

		if newLimit != nil {
			limitMinor, err := money.Parse(*newLimit, cur.MinorUnit)
			if err != nil || limitMinor <= 0 {
				return fmt.Errorf("%w: the new credit limit must be a positive amount in %s", creditcard.ErrInvalidLimitEvent, cur.Code)
			}
			ev, err := creditcard.RecordLimitEventTx(ctx, exec, acct.ID, effDate, limitMinor, creditcard.LimitIndexation, notes, database.TodayAt(database.Now()))
			if err != nil {
				return err
			}
			result.LimitEvent = &ev
		}

		if debtAmt != nil {
			movementMinor, err := resolveIndexDebtDelta(ctx, exec, acct.ID, effDate, cur.MinorUnit, in.DebtMode, *debtAmt)
			if err != nil {
				return err
			}
			desc := notes
			if desc == nil {
				defaultDesc := "Ajuste por indexación"
				desc = &defaultDesc
			}
			view, err := ledger.RecordIndexAdjustmentTx(ctx, exec, ledger.RecordIndexAdjustmentInput{
				AccountID:     acct.ID,
				Amount:        money.Format(movementMinor, cur.MinorUnit),
				Description:   desc,
				EffectiveDate: effStr,
			})
			if err != nil {
				return err
			}
			result.Transaction = &view
		}

		result.Card, err = creditcard.NewRepository(exec).Get(ctx, acct.ID)
		if err != nil {
			return err
		}
		record := ledger.Request{Key: in.RequestKey, AccountID: &acct.ID}
		if result.Transaction != nil {
			record.TransactionID = &result.Transaction.ID
		}
		return ledger.RecordRequestTx(ctx, exec, record)
	})
	if err != nil {
		return RecordIndexAdjustmentResult{}, err
	}
	return result, nil
}

func (s *Service) readIndexAdjustmentReplay(
	ctx context.Context, exec database.DBTX, request ledger.Request, result *RecordIndexAdjustmentResult,
) error {
	var err error
	if result.Card, err = creditcard.NewRepository(exec).Get(ctx, *request.AccountID); err != nil {
		return err
	}
	if request.TransactionID != nil {
		view, err := ledger.NewRepository(exec).GetView(ctx, *request.TransactionID)
		if err != nil {
			return err
		}
		result.Transaction = &view
	}
	return nil
}

// UpdateCardIndexAdjustment corrects an existing INDEX_ADJUSTMENT transaction.
func (s *Service) UpdateCardIndexAdjustment(ctx context.Context, id int64, in ledger.UpdateIndexAdjustmentInput) (ledger.TransactionView, error) {
	var view ledger.TransactionView
	err := s.inTx(ctx, "correcting an indexation adjustment", func(exec database.DBTX) error {
		mv, err := ledger.NewRepository(exec).GetMovementFor(ctx, id)
		if err != nil {
			return err
		}
		if _, err := creditcard.RequireCardTx(ctx, exec, mv.AccountID); err != nil {
			return err
		}
		card, err := creditcard.NewRepository(exec).Get(ctx, mv.AccountID)
		if err != nil {
			return err
		}
		if card.Denomination != creditcard.Indexed {
			return creditcard.ErrNotIndexedCard
		}
		view, err = ledger.UpdateIndexAdjustmentTx(ctx, exec, id, in)
		return err
	})
	if err != nil {
		return ledger.TransactionView{}, err
	}
	return view, nil
}

func resolveIndexDebtDelta(
	ctx context.Context, exec database.DBTX, cardID int64, effDate time.Time, minorUnit int,
	mode IndexDebtMode, raw string,
) (int64, error) {
	parsed, err := money.Parse(raw, minorUnit)
	if err != nil {
		return 0, fmt.Errorf("%w: %s", ledger.ErrInvalidAmount, err.Error())
	}
	switch mode {
	case "", IndexDebtNewTotal:
		if parsed < 0 {
			return 0, fmt.Errorf("%w: the new total debt cannot be negative", ledger.ErrInvalidAmount)
		}
		bal, err := ledger.NewRepository(exec).GetBalance(ctx, cardID, effDate)
		if err != nil {
			return 0, err
		}
		currentDebt := -bal.BalanceMinor
		deltaDebt := parsed - currentDebt
		if deltaDebt == 0 {
			return 0, fmt.Errorf("%w: the card's debt on %s is already that amount", ledger.ErrInvalidAmount, database.FormatDate(effDate))
		}
		return -deltaDebt, nil
	case IndexDebtDelta:
		if parsed == 0 {
			return 0, fmt.Errorf("%w: an index adjustment must be non-zero", ledger.ErrInvalidAmount)
		}
		return -parsed, nil
	default:
		return 0, fmt.Errorf("%w: unknown debt adjustment mode %q", creditcard.ErrInvalidInput, mode)
	}
}

func trimOptional(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
