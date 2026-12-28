package analytics

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/database"
	"github.com/MegaByteLombardo/finance-tracker/internal/ledger"
	"github.com/MegaByteLombardo/finance-tracker/internal/money"
)

// defaultCategoryChartCount is how many top categories are pre-selected when
// the user has not chosen a specific subset yet.
const defaultCategoryChartCount = 3

// categoryColorSlots matches the CSS custom property palette
// (--cat-series-0 .. --cat-series-7) in web/static/css/app.css.
const categoryColorSlots = 8

// CategoryHistoryRequest asks for a multi-category daily evolution chart over a
// dashboard preset.
type CategoryHistoryRequest struct {
	Preset Preset

	// Type selects ledger.Expense or ledger.Income. Only those two are accepted;
	// transfers, exchanges, opening balances and index adjustments are never
	// plotted (TD-068).
	Type ledger.TransactionType

	// CategoryIDs selects which categories to plot and compare.
	CategoryIDs []int64

	// ExplicitIDs distinguishes "the user cleared all checkboxes" (true with
	// empty CategoryIDs) from "no selection parameter was supplied yet" (false,
	// which auto-selects the top active categories).
	ExplicitIDs bool
}

// CategoryDayPoint is one category's net total on one calendar day, in the
// valuation base currency.
type CategoryDayPoint struct {
	Date            time.Time
	AmountMinor     int64
	AmountFormatted string

	// Complete is false when at least one flow for this category on this day
	// lacked a reference FX rate. The chart breaks the line there instead of
	// drawing zero (TD-067).
	Complete bool

	// HasActivity is true when at least one transaction landed on this day for
	// this category (even if a refund cancelled it out to zero).
	HasActivity bool
	Count       int
}

// CategoryStep records a day-over-day rise or drop between two consecutive
// complete days.
type CategoryStep struct {
	DayIndex       int
	Date           time.Time
	FromDate       time.Time
	FromMinor      int64
	ToMinor        int64
	DeltaMinor     int64
	DeltaFormatted string

	// Percent is DeltaMinor / FromMinor in basis points. Undefined when
	// FromMinor <= 0 (no ratio over zero or a net-refund day).
	Percent Ratio
}

// CategorySeries is one selected category's daily evolution, peaks, drops, and
// comparison against the previous period.
type CategorySeries struct {
	CategoryID   int64
	CategoryName string
	ColorIndex   int

	Points []CategoryDayPoint

	TotalMinor             int64
	TotalFormatted         string
	PreviousTotalMinor     int64
	PreviousTotalFormatted string

	// Change is current period total vs previous period total.
	Change Change

	// Share is TotalMinor as a part of all activity of the same type during the
	// period. Undefined when either is incomplete or the period total is <= 0.
	Share Ratio

	Count            int
	Complete         bool
	PreviousComplete bool
	IncompleteDays   int
	Missing          []MissingFlow

	HasPeak       bool
	PeakDayIndex  int
	PeakDate      time.Time
	PeakMinor     int64
	PeakFormatted string

	HasLow       bool
	LowDayIndex  int
	LowDate      time.Time
	LowMinor     int64
	LowFormatted string

	// PeakToLowPercent is (LowMinor - PeakMinor) / PeakMinor in basis points.
	// Undefined when either point is absent or PeakMinor <= 0.
	PeakToLowPercent Ratio

	HasMaxRise bool
	MaxRise    CategoryStep

	HasMaxDrop bool
	MaxDrop    CategoryStep
}

// CategorySummary lists one category with activity in the current or previous
// period, used to render the multi-select checkboxes and quick toggles.
type CategorySummary struct {
	CategoryID        int64
	CategoryName      string
	TotalMinor        int64
	TotalFormatted    string
	PreviousMinor     int64
	PreviousFormatted string
	Selected          bool
	ColorIndex        int
	HasMissing        bool
}

// CategoryHistory is the full computed model for the dashboard's category
// evolution card.
type CategoryHistory struct {
	Preset           Preset
	Type             ledger.TransactionType
	Today            time.Time
	Period           Period
	PreviousPeriod   Period
	HasPrevious      bool
	BaseCurrencyCode string
	BaseMinorUnit    int

	PeriodTotalMinor             int64
	PeriodTotalFormatted         string
	PreviousPeriodTotalMinor     int64
	PreviousPeriodTotalFormatted string
	PeriodComplete               bool
	PreviousPeriodComplete       bool

	SelectedTotalMinor             int64
	SelectedTotalFormatted         string
	SelectedPreviousTotalMinor     int64
	SelectedPreviousTotalFormatted string
	SelectedChange                 Change
	SelectedShare                  Ratio
	SelectedComplete               bool

	Categories     []CategorySummary
	Series         []CategorySeries
	IncompleteDays int
	Missing        []MissingFlow
}

// CategoryHistory computes the daily evolution of categories over a preset,
// ending today in Venezuela.
//
// It issues a constant number of queries regardless of preset or category
// count: the valuation snapshot and one ListFlows query spanning the previous
// and current periods together.
func (s *Service) CategoryHistory(ctx context.Context, req CategoryHistoryRequest) (CategoryHistory, error) {
	if _, ok := ParsePreset(string(req.Preset)); !ok {
		return CategoryHistory{}, fmt.Errorf("unknown category chart period %q", req.Preset)
	}
	flowType := req.Type
	if flowType == "" {
		flowType = ledger.Expense
	}
	// Name what is accepted rather than what is excluded (TD-045).
	switch flowType {
	case ledger.Expense, ledger.Income:
	default:
		return CategoryHistory{}, fmt.Errorf("category history accepts EXPENSE or INCOME only, got %q", flowType)
	}

	today := database.TodayAt(s.now())
	snapshot, err := s.valuation.Load(ctx, today)
	if err != nil {
		return CategoryHistory{}, err
	}
	base := snapshot.Base()
	earliest, hasEarliest := snapshot.EarliestActivity()
	period, hasPrevious := PeriodFor(req.Preset, today, earliest, hasEarliest)

	var prevPeriod Period
	flowsFrom := period.From
	if hasPrevious {
		prevPeriod = period.Previous()
		flowsFrom = prevPeriod.From
	}
	flows, err := s.ledger.ListFlows(ctx, flowsFrom, period.To)
	if err != nil {
		return CategoryHistory{}, fmt.Errorf("reading flows for category history: %w", err)
	}

	return buildCategoryHistory(req, flowType, today, period, prevPeriod, hasPrevious, flows,
		converter(snapshot.ConvertToBaseExact), base.Code, base.MinorUnit)
}

func buildCategoryHistory(
	req CategoryHistoryRequest,
	flowType ledger.TransactionType,
	today time.Time,
	period Period,
	prevPeriod Period,
	hasPrevious bool,
	flows []ledger.Flow,
	convert converter,
	baseCode string,
	baseMinorUnit int,
) (CategoryHistory, error) {
	type catDayKey struct {
		catID int64
		day   int
	}
	type catDayBucket struct {
		exact      *big.Rat
		count      int
		incomplete bool
	}
	type catAcc struct {
		id              int64
		name            string
		currentCount    int
		prevExact       *big.Rat
		prevComplete    bool
		currentComplete bool
		missing         map[string]*MissingFlow
		missingOrder    []string
	}

	numDays := period.Days()
	dayIndex := func(d time.Time) int {
		return int(d.Sub(period.From).Hours() / 24)
	}

	cats := make(map[int64]*catAcc)
	catOrder := make([]int64, 0)
	dayBuckets := make(map[catDayKey]*catDayBucket)

	ensureCat := func(id int64, name string) *catAcc {
		if acc, ok := cats[id]; ok {
			if acc.name == "" && name != "" {
				acc.name = name
			}
			return acc
		}
		if name == "" {
			name = uncategorised
		}
		acc := &catAcc{
			id:              id,
			name:            name,
			prevExact:       new(big.Rat),
			prevComplete:    true,
			currentComplete: true,
			missing:         make(map[string]*MissingFlow),
		}
		cats[id] = acc
		catOrder = append(catOrder, id)
		return acc
	}

	recordMissing := func(acc *catAcc, flow ledger.Flow, magnitude int64) {
		entry, seen := acc.missing[flow.CurrencyCode]
		if !seen {
			entry = &MissingFlow{CurrencyCode: flow.CurrencyCode, MinorUnit: flow.MinorUnit}
			acc.missing[flow.CurrencyCode] = entry
			acc.missingOrder = append(acc.missingOrder, flow.CurrencyCode)
		}
		if flowType == ledger.Income {
			entry.IncomeMinor += magnitude
		} else {
			entry.ExpenseMinor += magnitude
			if entry.ExpenseFrom.IsZero() || flow.Date.Before(entry.ExpenseFrom) {
				entry.ExpenseFrom = flow.Date
			}
			if flow.Date.After(entry.ExpenseTo) {
				entry.ExpenseTo = flow.Date
			}
		}
		entry.Count += flow.Count
	}

	for _, flow := range flows {
		if flow.Type != flowType {
			continue
		}
		inCurrent := period.Contains(flow.Date)
		inPrev := hasPrevious && prevPeriod.Contains(flow.Date)
		if !inCurrent && !inPrev {
			continue
		}

		var magnitude int64
		switch flow.Type {
		case ledger.Income:
			magnitude = flow.AmountMinor
		case ledger.Expense:
			magnitude = -flow.AmountMinor
		default:
			return CategoryHistory{}, fmt.Errorf("unexpected flow type %q in category history", flow.Type)
		}

		exact, ok, err := convert(magnitude, flow.CurrencyCode, flow.Date)
		if err != nil {
			return CategoryHistory{}, err
		}

		acc := ensureCat(flow.CategoryID, flow.CategoryName)

		if inCurrent {
			idx := dayIndex(flow.Date)
			if idx < 0 || idx >= numDays {
				continue
			}
			k := catDayKey{catID: flow.CategoryID, day: idx}
			b, seen := dayBuckets[k]
			if !seen {
				b = &catDayBucket{exact: new(big.Rat)}
				dayBuckets[k] = b
			}
			b.count += flow.Count
			acc.currentCount += flow.Count
			if !ok {
				b.incomplete = true
				acc.currentComplete = false
				recordMissing(acc, flow, magnitude)
				continue
			}
			b.exact.Add(b.exact, exact)
		} else if inPrev {
			if !ok {
				acc.prevComplete = false
				continue
			}
			acc.prevExact.Add(acc.prevExact, exact)
		}
	}

	// Build each category's rounded daily points and totals.
	// Each day bucket is rounded once (half to even), and the category total is
	// the integer sum of its daily buckets so chart points always match the
	// summary table total without 1-cent discrepancies.
	type builtCat struct {
		acc       *catAcc
		points    []CategoryDayPoint
		total     int64
		prevTotal int64
		incDays   int
	}

	built := make(map[int64]*builtCat, len(cats))
	result := CategoryHistory{
		Preset:                 req.Preset,
		Type:                   flowType,
		Today:                  today,
		Period:                 period,
		PreviousPeriod:         prevPeriod,
		HasPrevious:            hasPrevious,
		BaseCurrencyCode:       baseCode,
		BaseMinorUnit:          baseMinorUnit,
		PeriodComplete:         true,
		PreviousPeriodComplete: true,
		SelectedComplete:       true,
	}

	for _, id := range catOrder {
		acc := cats[id]
		bc := &builtCat{
			acc:    acc,
			points: make([]CategoryDayPoint, numDays),
		}

		for i := 0; i < numDays; i++ {
			d := period.From.AddDate(0, 0, i)
			pt := CategoryDayPoint{
				Date:     d,
				Complete: true,
			}
			if b, ok := dayBuckets[catDayKey{catID: id, day: i}]; ok {
				pt.HasActivity = true
				pt.Count = b.count
				if b.incomplete {
					pt.Complete = false
					bc.incDays++
				} else {
					rounded, err := money.RoundHalfEven(b.exact)
					if err != nil {
						return CategoryHistory{}, fmt.Errorf("rounding day %s for category %q: %w",
							database.FormatDate(d), acc.name, err)
					}
					pt.AmountMinor = rounded
					pt.AmountFormatted = money.Format(rounded, baseMinorUnit)
					bc.total += rounded
				}
			} else {
				pt.AmountFormatted = money.Format(0, baseMinorUnit)
			}
			bc.points[i] = pt
		}

		prevRounded, err := money.RoundHalfEven(acc.prevExact)
		if err != nil {
			return CategoryHistory{}, fmt.Errorf("rounding previous total for category %q: %w", acc.name, err)
		}
		bc.prevTotal = prevRounded

		if !acc.currentComplete {
			result.PeriodComplete = false
		}
		if hasPrevious && !acc.prevComplete {
			result.PreviousPeriodComplete = false
		}
		result.PeriodTotalMinor += bc.total
		result.PreviousPeriodTotalMinor += bc.prevTotal
		built[id] = bc
	}

	result.PeriodTotalFormatted = money.Format(result.PeriodTotalMinor, baseMinorUnit)
	result.PreviousPeriodTotalFormatted = money.Format(result.PreviousPeriodTotalMinor, baseMinorUnit)

	// Sort available categories: highest current total first, then previous total,
	// then name, then id.
	summaries := make([]CategorySummary, 0, len(cats))
	for _, id := range catOrder {
		bc := built[id]
		summaries = append(summaries, CategorySummary{
			CategoryID:        bc.acc.id,
			CategoryName:      bc.acc.name,
			TotalMinor:        bc.total,
			TotalFormatted:    money.Format(bc.total, baseMinorUnit),
			PreviousMinor:     bc.prevTotal,
			PreviousFormatted: money.Format(bc.prevTotal, baseMinorUnit),
			ColorIndex:        -1,
			HasMissing:        !bc.acc.currentComplete,
		})
	}
	sort.SliceStable(summaries, func(i, j int) bool {
		if summaries[i].TotalMinor != summaries[j].TotalMinor {
			return summaries[i].TotalMinor > summaries[j].TotalMinor
		}
		if summaries[i].PreviousMinor != summaries[j].PreviousMinor {
			return summaries[i].PreviousMinor > summaries[j].PreviousMinor
		}
		if summaries[i].CategoryName != summaries[j].CategoryName {
			return summaries[i].CategoryName < summaries[j].CategoryName
		}
		return summaries[i].CategoryID < summaries[j].CategoryID
	})

	// Determine selected IDs.
	selectedOrder := make([]int64, 0)
	selectedSet := make(map[int64]int) // categoryID -> colorIndex
	if !req.ExplicitIDs {
		for _, sum := range summaries {
			if len(selectedOrder) >= defaultCategoryChartCount {
				break
			}
			if sum.TotalMinor > 0 || sum.PreviousMinor > 0 || sum.HasMissing {
				selectedSet[sum.CategoryID] = len(selectedOrder) % categoryColorSlots
				selectedOrder = append(selectedOrder, sum.CategoryID)
			}
		}
	} else {
		seen := make(map[int64]struct{}, len(req.CategoryIDs))
		for _, id := range req.CategoryIDs {
			if id <= 0 {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			selectedSet[id] = len(selectedOrder) % categoryColorSlots
			selectedOrder = append(selectedOrder, id)
		}
	}

	// Mark summaries with selection & color slot.
	for i := range summaries {
		if ci, ok := selectedSet[summaries[i].CategoryID]; ok {
			summaries[i].Selected = true
			summaries[i].ColorIndex = ci
		}
	}
	result.Categories = summaries

	// Build series for each selected category that exists in flows.
	incompleteDaySet := make(map[int]struct{})
	aggMissing := make(map[string]*MissingFlow)
	var aggMissingOrder []string

	for _, id := range selectedOrder {
		bc, ok := built[id]
		if !ok {
			// Selected category has no transactions in either period; skip from
			// plotting or keep empty? Keep it in Series with zero points so the
			// user sees their checkbox is honored in the comparison table.
			continue
		}

		colorIdx := selectedSet[id]
		series := CategorySeries{
			CategoryID:             bc.acc.id,
			CategoryName:           bc.acc.name,
			ColorIndex:             colorIdx,
			Points:                 bc.points,
			TotalMinor:             bc.total,
			TotalFormatted:         money.Format(bc.total, baseMinorUnit),
			PreviousTotalMinor:     bc.prevTotal,
			PreviousTotalFormatted: money.Format(bc.prevTotal, baseMinorUnit),
			Count:                  bc.acc.currentCount,
			Complete:               bc.acc.currentComplete,
			PreviousComplete:       bc.acc.prevComplete,
			IncompleteDays:         bc.incDays,
		}

		bothComplete := series.Complete && (!hasPrevious || series.PreviousComplete)
		var err error
		if series.Change, err = compare(bc.prevTotal, bc.total, bothComplete, hasPrevious, baseMinorUnit); err != nil {
			return CategoryHistory{}, err
		}

		if result.PeriodComplete && series.Complete && result.PeriodTotalMinor > 0 {
			bp, defined, err := money.RatioBasisPoints(series.TotalMinor, result.PeriodTotalMinor)
			if err != nil {
				return CategoryHistory{}, fmt.Errorf("computing share for category %q: %w", series.CategoryName, err)
			}
			series.Share = Ratio{BasisPoints: bp, Defined: defined}
		}

		for _, code := range bc.acc.missingOrder {
			m := bc.acc.missing[code]
			mCopy := *m
			mCopy.IncomeFormatted = money.Format(mCopy.IncomeMinor, mCopy.MinorUnit)
			mCopy.ExpenseFormatted = money.Format(mCopy.ExpenseMinor, mCopy.MinorUnit)
			series.Missing = append(series.Missing, mCopy)

			agg, seen := aggMissing[code]
			if !seen {
				agg = &MissingFlow{CurrencyCode: code, MinorUnit: mCopy.MinorUnit}
				aggMissing[code] = agg
				aggMissingOrder = append(aggMissingOrder, code)
			}
			agg.IncomeMinor += mCopy.IncomeMinor
			agg.ExpenseMinor += mCopy.ExpenseMinor
			if !mCopy.ExpenseFrom.IsZero() && (agg.ExpenseFrom.IsZero() || mCopy.ExpenseFrom.Before(agg.ExpenseFrom)) {
				agg.ExpenseFrom = mCopy.ExpenseFrom
			}
			if mCopy.ExpenseTo.After(agg.ExpenseTo) {
				agg.ExpenseTo = mCopy.ExpenseTo
			}
			agg.Count += mCopy.Count
		}

		if !series.Complete {
			result.SelectedComplete = false
			for i, pt := range series.Points {
				if !pt.Complete {
					incompleteDaySet[i] = struct{}{}
				}
			}
		}
		if hasPrevious && !series.PreviousComplete {
			result.SelectedComplete = false
		}

		// Peak, Low, MaxRise, MaxDrop over complete days only.
		for i, pt := range series.Points {
			if !pt.Complete {
				continue
			}
			if pt.HasActivity {
				if !series.HasPeak || pt.AmountMinor > series.PeakMinor {
					series.HasPeak = true
					series.PeakDayIndex = i
					series.PeakDate = pt.Date
					series.PeakMinor = pt.AmountMinor
					series.PeakFormatted = pt.AmountFormatted
				}
			}
			if i > 0 && series.Points[i-1].Complete {
				prev := series.Points[i-1]
				delta := pt.AmountMinor - prev.AmountMinor
				if delta > 0 && (!series.HasMaxRise || delta > series.MaxRise.DeltaMinor) {
					step, serr := makeCategoryStep(i, prev, pt, delta, baseMinorUnit)
					if serr != nil {
						return CategoryHistory{}, fmt.Errorf("computing max rise for category %q: %w", series.CategoryName, serr)
					}
					series.HasMaxRise = true
					series.MaxRise = step
				}
				if delta < 0 && (!series.HasMaxDrop || delta < series.MaxDrop.DeltaMinor) {
					step, serr := makeCategoryStep(i, prev, pt, delta, baseMinorUnit)
					if serr != nil {
						return CategoryHistory{}, fmt.Errorf("computing max drop for category %q: %w", series.CategoryName, serr)
					}
					series.HasMaxDrop = true
					series.MaxDrop = step
				}
			}
		}

		// Low is the lowest complete active day strictly below Peak.
		if series.HasPeak {
			for i, pt := range series.Points {
				if !pt.Complete || !pt.HasActivity {
					continue
				}
				if pt.AmountMinor >= series.PeakMinor {
					continue
				}
				if !series.HasLow || pt.AmountMinor < series.LowMinor {
					series.HasLow = true
					series.LowDayIndex = i
					series.LowDate = pt.Date
					series.LowMinor = pt.AmountMinor
					series.LowFormatted = pt.AmountFormatted
				}
			}
			if series.HasLow && series.PeakMinor > 0 {
				bp, defined, err := money.RatioBasisPoints(series.LowMinor-series.PeakMinor, series.PeakMinor)
				if err != nil {
					return CategoryHistory{}, fmt.Errorf("computing peak-to-low ratio for category %q: %w", series.CategoryName, err)
				}
				series.PeakToLowPercent = Ratio{BasisPoints: bp, Defined: defined}
			}
		}

		result.SelectedTotalMinor += series.TotalMinor
		result.SelectedPreviousTotalMinor += series.PreviousTotalMinor
		result.Series = append(result.Series, series)
	}

	result.IncompleteDays = len(incompleteDaySet)
	for _, code := range aggMissingOrder {
		agg := aggMissing[code]
		agg.IncomeFormatted = money.Format(agg.IncomeMinor, agg.MinorUnit)
		agg.ExpenseFormatted = money.Format(agg.ExpenseMinor, agg.MinorUnit)
		result.Missing = append(result.Missing, *agg)
	}

	result.SelectedTotalFormatted = money.Format(result.SelectedTotalMinor, baseMinorUnit)
	result.SelectedPreviousTotalFormatted = money.Format(result.SelectedPreviousTotalMinor, baseMinorUnit)

	var err error
	if result.SelectedChange, err = compare(result.SelectedPreviousTotalMinor, result.SelectedTotalMinor,
		result.SelectedComplete, hasPrevious, baseMinorUnit); err != nil {
		return CategoryHistory{}, err
	}
	if result.PeriodComplete && result.SelectedComplete && result.PeriodTotalMinor > 0 {
		bp, defined, err := money.RatioBasisPoints(result.SelectedTotalMinor, result.PeriodTotalMinor)
		if err != nil {
			return CategoryHistory{}, fmt.Errorf("computing selected share: %w", err)
		}
		result.SelectedShare = Ratio{BasisPoints: bp, Defined: defined}
	}

	return result, nil
}

func makeCategoryStep(idx int, prev, curr CategoryDayPoint, delta int64, minorUnit int) (CategoryStep, error) {
	step := CategoryStep{
		DayIndex:       idx,
		Date:           curr.Date,
		FromDate:       prev.Date,
		FromMinor:      prev.AmountMinor,
		ToMinor:        curr.AmountMinor,
		DeltaMinor:     delta,
		DeltaFormatted: money.Format(delta, minorUnit),
	}
	if prev.AmountMinor > 0 {
		bp, defined, err := money.RatioBasisPoints(delta, prev.AmountMinor)
		if err != nil {
			return CategoryStep{}, err
		}
		if defined {
			step.Percent = Ratio{BasisPoints: bp, Defined: true}
		}
	}
	return step, nil
}
