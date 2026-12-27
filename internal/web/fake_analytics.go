package web

import (
	"context"
	"sync"
	"time"
)

// FakeAnalytics is the in-memory stand-in for the M6 dashboard service.
//
// It computes nothing financial. By default it echoes the net worth the
// FakeRateStore holds -- so the M5 tests that set a net worth there still drive
// the dashboard -- flat across the period, with the fake ledger's accounts as
// an unvalued breakdown. A test that needs particular analytics sets them with
// Set. Every rule the real service applies is tested against SQLite in
// internal/analytics and internal/valuation.
type FakeAnalytics struct {
	mu sync.Mutex

	services *FakeServices

	dashboard       *DashboardAnalytics
	monthCashFlow   *CashFlow
	recap           *Recap
	categoryHistory *CategoryHistory
	drilldown       *CategoryDrilldown
	err             error

	// Requested records the presets asked for, so a test can check what a
	// handler passed through.
	Requested []DashboardPreset

	// RecapRequests records the recaps asked for.
	RecapRequests []RecapRequest

	// CategoryHistoryRequests records category history calls.
	CategoryHistoryRequests []CategoryHistoryRequest

	// DrilldownRequests records the drill-downs asked for.
	DrilldownRequests []CategoryDrilldownRequest
}

// Set makes Dashboard return this value, with the requested preset filled in.
func (f *FakeAnalytics) Set(d DashboardAnalytics) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dashboard = &d
}

// SetError makes Dashboard fail.
func (f *FakeAnalytics) SetError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *FakeAnalytics) Dashboard(ctx context.Context, preset DashboardPreset) (DashboardAnalytics, error) {
	f.mu.Lock()
	f.Requested = append(f.Requested, preset)
	override, err := f.dashboard, f.err
	f.mu.Unlock()

	if err != nil {
		return DashboardAnalytics{}, err
	}
	if override != nil {
		out := *override
		out.Preset = preset
		return out, nil
	}

	worth, err := f.services.Rates.GetCurrentNetWorth(ctx)
	if err != nil {
		return DashboardAnalytics{}, err
	}
	if len(worth.Components) == 0 {
		totals, err := f.services.ListCurrencyTotals(ctx, true)
		if err != nil {
			return DashboardAnalytics{}, err
		}
		for _, total := range totals {
			worth.Components = append(worth.Components, NetWorthComponent{
				CurrencyCode:     total.CurrencyCode,
				CurrencyName:     total.CurrencyName,
				CurrencySymbol:   total.CurrencySymbol,
				MinorUnit:        total.MinorUnit,
				AccountCount:     total.AccountCount,
				BalanceMinor:     total.TotalMinor,
				BalanceFormatted: total.TotalFormatted,
			})
		}
	}
	if len(worth.Accounts) == 0 {
		balances, err := f.services.ListAccountBalances(ctx, true)
		if err != nil {
			return DashboardAnalytics{}, err
		}
		for _, b := range balances {
			if !b.IsActive && b.BalanceMinor == 0 {
				continue
			}
			worth.Accounts = append(worth.Accounts, NetWorthAccount{
				AccountID:        b.AccountID,
				AccountName:      b.AccountName,
				AccountType:      string(b.AccountType),
				Nature:           fakeNature(b.AccountType),
				Institution:      b.Institution,
				IsActive:         b.IsActive,
				CurrencyCode:     b.CurrencyCode,
				CurrencySymbol:   b.CurrencySymbol,
				BalanceMinor:     b.BalanceMinor,
				BalanceFormatted: b.BalanceFormatted,
			})
		}
	}

	today := time.Now().In(economicLocation)
	to := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	days := map[DashboardPreset]int{
		DashboardPreset7D: 7, DashboardPreset30D: 30, DashboardPreset90D: 90, DashboardPreset1Y: 365,
	}[preset]
	if days == 0 {
		days = 1
	}
	from := to.AddDate(0, 0, -(days - 1))

	out := DashboardAnalytics{
		Preset:      preset,
		Today:       to,
		PeriodFrom:  from,
		PeriodTo:    to,
		HasPrevious: preset != DashboardPresetAll,
		NetWorth:    worth,
		Opening: NetWorthPoint{
			Date: from.AddDate(0, 0, -1), TotalMinor: worth.TotalMinor,
			TotalFormatted: worth.TotalFormatted, Complete: worth.Complete,
		},
		Change: Change{Defined: true, AmountFormatted: "0.00"},
		CashFlow: CashFlow{
			From: from, To: to, Complete: true,
			IncomeFormatted: "0.00", ExpenseFormatted: "0.00", NetFormatted: "0.00",
		},
		Spending: Spending{TotalFormatted: "0.00", DailyAverageFormatted: "0.00", PreviousTotalFormatted: "0.00"},
	}
	if out.HasPrevious {
		out.PreviousFrom = from.AddDate(0, 0, -days)
		out.PreviousTo = from.AddDate(0, 0, -1)
	}
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		out.Points = append(out.Points, NetWorthPoint{
			Date: day, TotalMinor: worth.TotalMinor, TotalFormatted: worth.TotalFormatted, Complete: worth.Complete,
		})
	}
	return out, nil
}

// SetMonthCashFlow makes MonthToDateCashFlow return this value.
func (f *FakeAnalytics) SetMonthCashFlow(cf CashFlow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.monthCashFlow = &cf
}

// MonthToDateCashFlow returns what a test set, or an empty, complete month. It
// never adds up the fake ledger: that arithmetic is internal/analytics' and is
// tested there against SQLite.
func (f *FakeAnalytics) MonthToDateCashFlow(_ context.Context) (CashFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return CashFlow{}, f.err
	}
	if f.monthCashFlow != nil {
		return *f.monthCashFlow, nil
	}
	return CashFlow{
		CurrencyCode: "USD", Complete: true,
		IncomeFormatted: "0.00", ExpenseFormatted: "0.00", NetFormatted: "0.00",
	}, nil
}

// SetRecap makes Recap return this value.
func (f *FakeAnalytics) SetRecap(r Recap) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recap = &r
}

// Recap returns what a test set, or an empty month with nothing to compare. It
// computes nothing: the recap's arithmetic is internal/analytics' and is tested
// there against SQLite.
func (f *FakeAnalytics) Recap(_ context.Context, req RecapRequest) (Recap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.RecapRequests = append(f.RecapRequests, req)
	if f.err != nil {
		return Recap{}, f.err
	}
	if f.recap != nil {
		return *f.recap, nil
	}
	today := time.Now().In(economicLocation)
	from := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	empty := CashFlow{CurrencyCode: "USD", Complete: true,
		IncomeFormatted: "0.00", ExpenseFormatted: "0.00", NetFormatted: "0.00"}
	return Recap{
		Granularity: req.Granularity, Today: from.AddDate(0, 1, 0),
		PeriodFrom: from, PeriodTo: from.AddDate(0, 1, -1), FullTo: from.AddDate(0, 1, -1),
		BaseCurrencyCode: "USD",
		Opening:          NetWorth{BaseCurrencyCode: "USD", TotalFormatted: "0.00", Complete: true},
		Closing:          NetWorth{BaseCurrencyCode: "USD", TotalFormatted: "0.00", Complete: true},
		Change:           Change{Defined: true, AmountFormatted: "0.00"},
		PreviousChange:   Change{Reason: ChangeReasonNoPreviousPeriod},
		CashFlow:         empty, PreviousCashFlow: empty,
		IncomeChange:                 Change{Reason: ChangeReasonNoPreviousPeriod},
		NetCashFlowChange:            Change{Reason: ChangeReasonNoPreviousPeriod},
		ExpenseChange:                Change{Reason: ChangeReasonNoPreviousPeriod},
		ExpenseDailyAverageFormatted: "0.00", PreviousExpenseDailyAverageFormatted: "0.00",
		ExpenseDailyAverageChange: Change{Reason: ChangeReasonNoPreviousPeriod},
	}, nil
}

// SetCategoryHistory makes CategoryHistory return this value.
func (f *FakeAnalytics) SetCategoryHistory(h CategoryHistory) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.categoryHistory = &h
}

func (f *FakeAnalytics) CategoryHistory(_ context.Context, req CategoryHistoryRequest) (CategoryHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.CategoryHistoryRequests = append(f.CategoryHistoryRequests, req)
	if f.err != nil {
		return CategoryHistory{}, f.err
	}
	if f.categoryHistory != nil {
		out := *f.categoryHistory
		out.Preset = req.Preset
		if req.Type != "" {
			out.Type = req.Type
		}
		return out, nil
	}
	today := time.Now().In(economicLocation)
	to := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	days := map[DashboardPreset]int{
		DashboardPreset7D: 7, DashboardPreset30D: 30, DashboardPreset90D: 90, DashboardPreset1Y: 365,
	}[req.Preset]
	if days == 0 {
		days = 1
	}
	from := to.AddDate(0, 0, -(days - 1))
	t := req.Type
	if t == "" {
		t = CategoryTypeExpense
	}
	return CategoryHistory{
		Preset: req.Preset, Type: t, Today: to,
		PeriodFrom: from, PeriodTo: to, HasPrevious: req.Preset != DashboardPresetAll,
		BaseCurrencyCode: "USD", BaseMinorUnit: 2,
		PeriodTotalFormatted: "0.00", PreviousPeriodTotalFormatted: "0.00",
		SelectedTotalFormatted: "0.00", SelectedPreviousTotalFormatted: "0.00",
		PeriodComplete: true, PreviousPeriodComplete: true, SelectedComplete: true,
		SelectedChange: Change{Defined: true, AmountFormatted: "0.00"},
	}, nil
}

// SetDrilldown makes CategoryTransactions return this value.
func (f *FakeAnalytics) SetDrilldown(d CategoryDrilldown) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drilldown = &d
}

// CategoryTransactions returns what a test set, or an empty drill-down for the
// requested period.
func (f *FakeAnalytics) CategoryTransactions(_ context.Context, req CategoryDrilldownRequest) (CategoryDrilldown, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.DrilldownRequests = append(f.DrilldownRequests, req)
	if f.err != nil {
		return CategoryDrilldown{}, f.err
	}
	if f.drilldown != nil {
		out := *f.drilldown
		out.FlowType = req.FlowType
		out.From = req.From
		out.To = req.To
		out.Other = req.Other
		if req.CategoryID > 0 {
			out.CategoryID = req.CategoryID
		}
		return out, nil
	}
	name := ""
	if req.Other {
		name = "Otras categorías"
	}
	return CategoryDrilldown{
		CategoryID:       req.CategoryID,
		CategoryName:     name,
		FlowType:         req.FlowType,
		Other:            req.Other,
		From:             req.From,
		To:               req.To,
		BaseCurrencyCode: "USD",
		Complete:         true,
		TotalFormatted:   "0.00",
	}, nil
}

var _ AnalyticsService = (*FakeAnalytics)(nil)

// fakeNature mirrors account.Type.Nature for the fake dashboard.
func fakeNature(t AccountType) string {
	if t.IsLiability() {
		return "LIABILITY"
	}
	return "ASSET"
}
