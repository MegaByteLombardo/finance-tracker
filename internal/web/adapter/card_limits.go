package adapter

import (
	"context"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/application"
	"github.com/MegaByteLombardo/finance-tracker/internal/creditcard"
	"github.com/MegaByteLombardo/finance-tracker/internal/database"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
	"github.com/MegaByteLombardo/finance-tracker/internal/money"
	"github.com/MegaByteLombardo/finance-tracker/internal/web"
)

func (a *cardAdapter) RecordIndexAdjustment(ctx context.Context, in web.RecordIndexAdjustmentInput) (web.RecordIndexAdjustmentResult, error) {
	res, err := a.app.RecordIndexAdjustment(ctx, application.RecordIndexAdjustmentInput{
		RequestKey:    in.RequestKey,
		CardAccountID: in.CardAccountID,
		EffectiveDate: in.EffectiveDate,
		NewLimit:      in.NewLimit,
		DebtMode:      application.IndexDebtMode(in.DebtMode),
		DebtAmount:    in.DebtAmount,
		Notes:         in.Notes,
	})
	if err != nil {
		return web.RecordIndexAdjustmentResult{}, TranslateCardError(err)
	}
	out := web.RecordIndexAdjustmentResult{
		RecordedLimit: res.LimitEvent != nil,
	}
	if res.Transaction != nil {
		out.TransactionID = res.Transaction.ID
	}
	return out, nil
}

func (a *cardAdapter) UpdateIndexAdjustment(ctx context.Context, id int64, in web.UpdateIndexAdjustmentInput) (web.TransactionView, error) {
	view, err := a.app.UpdateCardIndexAdjustment(ctx, id, ledger.UpdateIndexAdjustmentInput{
		Amount:        in.Amount,
		Description:   in.Description,
		EffectiveDate: in.EffectiveDate,
	})
	if err != nil {
		return web.TransactionView{}, TranslateCardError(err)
	}
	return *toWebTransactionView(&view), nil
}

func (a *cardAdapter) LimitEvent(ctx context.Context, accountID, eventID int64) (web.CardLimitEventView, error) {
	card, err := a.svc.Get(ctx, accountID)
	if err != nil {
		return web.CardLimitEventView{}, TranslateCardError(err)
	}
	ev, err := a.svc.GetLimitEvent(ctx, accountID, eventID)
	if err != nil {
		return web.CardLimitEventView{}, TranslateCardError(err)
	}
	return toWebLimitEvent(ev, card.MinorUnit), nil
}

func (a *cardAdapter) RecordLimitChange(ctx context.Context, accountID int64, in web.CardLimitChangeInput) error {
	_, err := a.svc.RecordLimitChange(ctx, accountID, creditcard.LimitChangeInput{
		EffectiveDate: in.EffectiveDate,
		Limit:         in.Limit,
		Reason:        creditcard.LimitReason(in.Reason),
		Notes:         in.Notes,
	})
	return TranslateCardError(err)
}

func (a *cardAdapter) UpdateLimitEvent(ctx context.Context, accountID, eventID int64, in web.CardLimitChangeInput) error {
	_, err := a.svc.UpdateLimitEvent(ctx, accountID, eventID, creditcard.LimitChangeInput{
		EffectiveDate: in.EffectiveDate,
		Limit:         in.Limit,
		Reason:        creditcard.LimitReason(in.Reason),
		Notes:         in.Notes,
	})
	return TranslateCardError(err)
}

func (a *cardAdapter) DeleteLimitEvent(ctx context.Context, accountID, eventID int64) error {
	return TranslateCardError(a.svc.DeleteLimitEvent(ctx, accountID, eventID))
}

func (a *cardAdapter) LimitEvaluation(ctx context.Context, accountID int64) (web.CardLimitEvaluationView, error) {
	standingView, err := a.svc.Standing(ctx, accountID)
	if err != nil {
		return web.CardLimitEvaluationView{}, TranslateCardError(err)
	}
	events, err := a.svc.ListLimitEvents(ctx, accountID)
	if err != nil {
		return web.CardLimitEvaluationView{}, TranslateCardError(err)
	}

	today := database.TodayAt(time.Now())
	var (
		baseCode  string
		baseMinor int
		convert   creditcard.BaseRateConverter
	)
	if a.valuation != nil {
		if snap, err := a.valuation.Load(ctx, today); err == nil {
			base := snap.Base()
			baseCode = base.Code
			baseMinor = base.MinorUnit
			if baseCode != standingView.Account.CurrencyCode {
				convert = func(amountMinor int64, on time.Time) (int64, bool, error) {
					rat, ok, err := snap.ConvertToBaseExact(amountMinor, standingView.Account.CurrencyCode, on)
					if err != nil || !ok {
						return 0, ok, err
					}
					rounded, err := money.RoundHalfEven(rat)
					if err != nil {
						return 0, false, err
					}
					return rounded, true, nil
				}
			}
		}
	}

	eval, err := creditcard.DeriveLimitEvaluation(events, standingView.Standing, today, convert)
	if err != nil {
		return web.CardLimitEvaluationView{}, TranslateCardError(err)
	}

	cardView := toWebCreditCard(standingView.View)
	mu := standingView.MinorUnit
	out := web.CardLimitEvaluationView{
		Card:                  cardView,
		BaseCurrencyCode:      baseCode,
		HasHistory:            eval.HasHistory,
		RealIncreaseCount:     eval.RealIncreaseCount,
		IndexationCount:       eval.IndexationCount,
		AvgDaysBetweenReal:    eval.AvgDaysBetweenReal,
		HasAvgDaysBetweenReal: eval.HasAvgDaysBetweenReal,
		DaysSinceLastReal:     eval.DaysSinceLastReal,
		HasDaysSinceLastReal:  eval.HasDaysSinceLastReal,
	}
	if eval.HasHistory {
		out.InitialLimitFormatted = money.Format(eval.InitialLimitMinor, mu)
		out.CurrentLimitFormatted = money.Format(eval.CurrentLimitMinor, mu)
		out.RealNetGrowthFormatted = money.Format(eval.RealNetGrowthMinor, mu)
		out.RealNetGrowthPositive = eval.RealNetGrowthMinor > 0
		if eval.InitialBaseMinor != nil {
			out.HasInitialBase = true
			out.InitialBaseFormatted = money.Format(*eval.InitialBaseMinor, baseMinor)
		}
		if eval.CurrentBaseMinor != nil {
			out.HasCurrentBase = true
			out.CurrentBaseFormatted = money.Format(*eval.CurrentBaseMinor, baseMinor)
		}
		if eval.RealNetGrowthBaseMinor != nil {
			out.HasRealNetGrowthBase = true
			out.RealNetGrowthBaseFormatted = money.Format(*eval.RealNetGrowthBaseMinor, baseMinor)
			out.RealNetGrowthBasePositive = *eval.RealNetGrowthBaseMinor > 0
		}
	}

	// Reverse order for display: newest limit event first.
	out.Intervals = make([]web.CardLimitIntervalView, 0, len(eval.Intervals))
	for i := len(eval.Intervals) - 1; i >= 0; i-- {
		it := eval.Intervals[i]
		row := web.CardLimitIntervalView{
			Event:             toWebLimitEvent(it.Event, mu),
			HasPrevious:       it.HasPrevious,
			DaysSincePrev:     it.DaysSincePrev,
			DeltaFormatted:    money.Format(it.DeltaMinor, mu),
			DeltaPositive:     it.DeltaMinor > 0,
			CyclesClosed:      it.CyclesClosed,
			CyclesPaid:        it.CyclesPaid,
			CyclesMinimumMet:  it.CyclesMinimumMet,
			CyclesOverdue:     it.CyclesOverdue,
			PaymentsCount:     it.PaymentsCount,
			PaymentsFormatted: money.Format(it.PaymentsTotalMinor, mu),
		}
		if it.BaseEquivalentMinor != nil {
			row.HasBaseEquivalent = true
			row.BaseEquivalentFormatted = money.Format(*it.BaseEquivalentMinor, baseMinor)
		}
		if it.DeltaBPDefined {
			row.DeltaRatio = web.Ratio{
				BasisPoints: it.DeltaBP,
				Defined:     true,
				Formatted:   money.Format(it.DeltaBP, 2),
			}
		}
		if it.BaseDeltaMinor != nil {
			row.HasBaseDelta = true
			row.BaseDeltaFormatted = money.Format(*it.BaseDeltaMinor, baseMinor)
			row.BaseDeltaPositive = *it.BaseDeltaMinor > 0
		}
		if it.PeakUtilizationValid {
			row.PeakUtilization = web.Ratio{
				BasisPoints: it.PeakUtilizationBP,
				Defined:     true,
				Formatted:   money.Format(it.PeakUtilizationBP, 2),
			}
		}
		out.Intervals = append(out.Intervals, row)
	}
	return out, nil
}

func toWebLimitEvent(ev creditcard.LimitEvent, minorUnit int) web.CardLimitEventView {
	return web.CardLimitEventView{
		ID:             ev.ID,
		EffectiveDate:  ev.EffectiveDate,
		LimitFormatted: money.Format(ev.LimitMinor, minorUnit),
		Reason:         string(ev.Reason),
		ReasonLabel:    web.LimitReasonLabel(string(ev.Reason)),
		IsReal:         ev.Reason.IsRealExpansion(),
		IsIndexation:   ev.Reason == creditcard.LimitIndexation,
		Notes:          ev.Notes,
	}
}
