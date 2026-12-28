package creditcard

import (
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/money"
)

// BaseRateConverter converts an amount in the card's currency into the valuation
// base currency as of a calendar date. Returns ok=false when no FX rate exists
// on or before that date.
type BaseRateConverter func(amountMinor int64, on time.Time) (baseMinor int64, ok bool, err error)

// LimitInterval summarizes one limit event along with how the card behaved in
// the period immediately preceding it.
type LimitInterval struct {
	Event LimitEvent

	// BaseEquivalentMinor is Event.LimitMinor converted at Event.EffectiveDate.
	BaseEquivalentMinor *int64

	// DeltaMinor and DeltaBasisPoints compare against the immediately preceding event.
	HasPrevious    bool
	PreviousDate   time.Time
	DaysSincePrev  int
	DeltaMinor     int64
	DeltaBP        int64
	DeltaBPDefined bool
	BaseDeltaMinor *int64

	// Payment and utilization context observed during [PreviousDate, Event.EffectiveDate].
	CyclesClosed         int
	CyclesPaid           int
	CyclesMinimumMet     int
	CyclesOverdue        int
	PaymentsCount        int
	PaymentsTotalMinor   int64
	PeakUtilizationBP    int64
	PeakUtilizationValid bool
}

// LimitEvaluation is the derived summary of a card's limit evolution (M8.2+).
// Real credit line expansions (INCREASE / DECREASE) are strictly separated from
// indexation re-expressions (INDEXATION) and data corrections (CORRECTION).
type LimitEvaluation struct {
	HasHistory        bool
	InitialLimitMinor int64
	InitialBaseMinor  *int64
	CurrentLimitMinor int64
	CurrentBaseMinor  *int64

	// RealNetGrowthMinor sums (limit - previous) across INCREASE and DECREASE
	// events only, excluding INDEXATION and CORRECTION.
	RealNetGrowthMinor     int64
	RealNetGrowthBaseMinor *int64
	RealIncreaseCount      int
	IndexationCount        int
	AvgDaysBetweenReal     int
	HasAvgDaysBetweenReal  bool
	DaysSinceLastReal      int
	HasDaysSinceLastReal   bool

	Intervals []LimitInterval
}

// DeriveLimitEvaluation computes limit growth, base-currency equivalents and
// payment/utilization context for each recorded limit event. Pure function;
// never writes to the database and uses integer/exact arithmetic only.
func DeriveLimitEvaluation(
	events []LimitEvent, standing Standing, today time.Time, convert BaseRateConverter,
) (LimitEvaluation, error) {
	if len(events) == 0 {
		return LimitEvaluation{}, nil
	}

	eval := LimitEvaluation{
		HasHistory:        true,
		InitialLimitMinor: events[0].LimitMinor,
		CurrentLimitMinor: events[len(events)-1].LimitMinor,
		Intervals:         make([]LimitInterval, 0, len(events)),
	}

	var (
		realDates       []time.Time
		realBaseSum     int64
		allRealHaveBase = true
		hasAnyReal      bool
	)

	for i, ev := range events {
		interval := LimitInterval{Event: ev}
		if convert != nil {
			if base, ok, err := convert(ev.LimitMinor, ev.EffectiveDate); err != nil {
				return LimitEvaluation{}, err
			} else if ok {
				interval.BaseEquivalentMinor = &base
			}
		}

		if i == 0 {
			eval.InitialBaseMinor = interval.BaseEquivalentMinor
		} else {
			prev := events[i-1]
			prevInterval := eval.Intervals[i-1]
			interval.HasPrevious = true
			interval.PreviousDate = prev.EffectiveDate
			interval.DaysSincePrev = calendarDaysBetween(prev.EffectiveDate, ev.EffectiveDate)
			interval.DeltaMinor = ev.LimitMinor - prev.LimitMinor

			if bp, ok, err := money.RatioBasisPoints(interval.DeltaMinor, prev.LimitMinor); err == nil && ok {
				interval.DeltaBP = bp
				interval.DeltaBPDefined = true
			}
			if interval.BaseEquivalentMinor != nil && prevInterval.BaseEquivalentMinor != nil {
				bd := *interval.BaseEquivalentMinor - *prevInterval.BaseEquivalentMinor
				interval.BaseDeltaMinor = &bd
			}

			populatePeriodContext(&interval, prev, ev.EffectiveDate, standing)
		}

		if ev.Reason == LimitIncrease {
			eval.RealIncreaseCount++
			realDates = append(realDates, ev.EffectiveDate)
		}
		if ev.Reason == LimitIndexation {
			eval.IndexationCount++
		}
		if ev.Reason.IsRealExpansion() && interval.HasPrevious {
			hasAnyReal = true
			eval.RealNetGrowthMinor += interval.DeltaMinor
			if interval.BaseDeltaMinor != nil {
				realBaseSum += *interval.BaseDeltaMinor
			} else {
				allRealHaveBase = false
			}
		}

		eval.Intervals = append(eval.Intervals, interval)
	}

	eval.CurrentBaseMinor = eval.Intervals[len(eval.Intervals)-1].BaseEquivalentMinor
	if hasAnyReal && allRealHaveBase && convert != nil {
		eval.RealNetGrowthBaseMinor = &realBaseSum
	}
	if len(realDates) >= 2 {
		totalDays := calendarDaysBetween(realDates[0], realDates[len(realDates)-1])
		eval.AvgDaysBetweenReal = totalDays / (len(realDates) - 1)
		eval.HasAvgDaysBetweenReal = true
	} else if len(realDates) == 1 {
		days := calendarDaysBetween(events[0].EffectiveDate, realDates[0])
		eval.AvgDaysBetweenReal = days
		eval.HasAvgDaysBetweenReal = true
	}
	if len(realDates) > 0 {
		eval.DaysSinceLastReal = calendarDaysBetween(realDates[len(realDates)-1], today)
		eval.HasDaysSinceLastReal = true
	}

	return eval, nil
}

func populatePeriodContext(interval *LimitInterval, prev LimitEvent, until time.Time, standing Standing) {
	from := prev.EffectiveDate
	for _, c := range standing.Cycles {
		if c.Status == StatusOpen {
			continue
		}
		if c.ClosingDate.Before(from) || c.ClosingDate.After(until) {
			continue
		}
		interval.CyclesClosed++
		switch c.Status {
		case StatusPaid:
			interval.CyclesPaid++
		case StatusMinimumMet:
			interval.CyclesMinimumMet++
		case StatusOverdue:
			interval.CyclesOverdue++
		}
	}

	var maxDebt int64
	for _, p := range standing.Placed {
		if p.Date.Before(from) || p.Date.After(until) {
			continue
		}
		if p.Role == RolePayment {
			interval.PaymentsCount++
			interval.PaymentsTotalMinor += p.AmountMinor
		}
	}

	// Track peak debt over the period from daily balance steps.
	var balance int64
	for _, p := range standing.Placed {
		if p.Date.After(until) {
			break
		}
		balance += p.AmountMinor
		if !p.Date.Before(from) {
			debt := max(0, -balance)
			if debt > maxDebt {
				maxDebt = debt
			}
		}
	}
	if prev.LimitMinor > 0 && (interval.PaymentsCount > 0 || interval.CyclesClosed > 0 || maxDebt > 0) {
		if bp, ok, err := money.RatioBasisPoints(maxDebt, prev.LimitMinor); err == nil && ok {
			interval.PeakUtilizationBP = bp
			interval.PeakUtilizationValid = true
		}
	}
}

func calendarDaysBetween(from, to time.Time) int {
	a := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	return int(b.Sub(a) / (24 * time.Hour))
}
