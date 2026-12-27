package web

import (
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CategoryChartOption is one checkbox item in the category evolution selector.
type CategoryChartOption struct {
	CategoryID     int64
	CategoryName   string
	TotalFormatted string
	Selected       bool
	ColorIndex     int // 0..7 when selected, -1 otherwise
	HasActivity    bool
	HasMissing     bool
}

// CategoryHistoryMissing is an unvalued flow belonging to a selected category.
type CategoryHistoryMissing struct {
	CurrencyCode     string
	BaseCurrencyCode string
	AmountFormatted  string
	IsIncome         bool
	From             string
	To               string
	SingleDay        bool
	FormURL          string
	PairLabel        string
}

// CategoryHistoryView holds everything the dashboard's #category-history card
// renders.
type CategoryHistoryView struct {
	Available    bool
	ErrorMessage string

	Preset       DashboardPreset
	Type         CategoryType
	IsIncome     bool
	CurrencyCode string

	PeriodFromLabel string
	PeriodToLabel   string
	PrevFromLabel   string
	PrevToLabel     string
	HasPrevious     bool

	Chart   CategoryChartView
	Series  []CategorySeries
	Options []CategoryChartOption

	Periods    []PeriodOption
	ExpenseURL string
	IncomeURL  string
	TopURL     string
	ClearURL   string

	// Form hidden field values so a plain GET or htmx checkbox change keeps
	// the rest of the dashboard state intact.
	PeriodParam   string
	ChartParam    string
	CatChartParam string
	CatTypeParam  string

	PeriodTotalFormatted   string
	PeriodComplete         bool
	SelectedTotalFormatted string
	SelectedPrevFormatted  string
	SelectedChange         Change
	SelectedShare          Ratio
	SelectedComplete       bool
	HasSelected            bool

	IncompleteDays int
	Missing        []CategoryHistoryMissing

	// ExplicitEmpty is true when the user cleared all checkboxes (as opposed
	// to a period that simply has no flows).
	ExplicitEmpty bool
}

type categoryChartParams struct {
	Preset      DashboardPreset
	KeepPreset  string // non-empty when ?cat_chart= was explicitly supplied
	Type        CategoryType
	KeepType    string // non-empty when ?cat_type= was explicitly supplied
	CategoryIDs []int64
	ExplicitIDs bool
	KeepIDs     string // "none" or "1,2,3" when explicitly supplied
}

func parseCategoryChartParams(q url.Values, pagePeriod DashboardPreset) categoryChartParams {
	p := categoryChartParams{
		Preset: pagePeriod,
		Type:   CategoryTypeExpense,
	}

	if rawChart := strings.TrimSpace(q.Get("cat_chart")); rawChart != "" {
		for _, preset := range DashboardPresets() {
			if strings.EqualFold(rawChart, string(preset)) {
				p.Preset = preset
				p.KeepPreset = string(preset)
				break
			}
		}
	}

	if rawType := strings.ToUpper(strings.TrimSpace(q.Get("cat_type"))); rawType != "" {
		switch CategoryType(rawType) {
		case CategoryTypeExpense:
			p.Type = CategoryTypeExpense
			p.KeepType = string(CategoryTypeExpense)
		case CategoryTypeIncome:
			p.Type = CategoryTypeIncome
			p.KeepType = string(CategoryTypeIncome)
		}
	}

	rawIDs, hasRawIDs := q["cat_ids"]
	hasSetFlag := q.Get("cat_ids_set") == "1"

	if hasRawIDs || hasSetFlag {
		p.ExplicitIDs = true
		seen := make(map[int64]struct{})
		var parsed []int64
		for _, raw := range rawIDs {
			for _, token := range strings.Split(raw, ",") {
				token = strings.TrimSpace(token)
				if token == "" || strings.EqualFold(token, "none") {
					continue
				}
				id, err := strconv.ParseInt(token, 10, 64)
				if err != nil || id <= 0 {
					continue
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				parsed = append(parsed, id)
			}
		}
		p.CategoryIDs = parsed
		if len(parsed) == 0 {
			p.KeepIDs = "none"
		} else {
			parts := make([]string, len(parsed))
			for i, id := range parsed {
				parts[i] = strconv.FormatInt(id, 10)
			}
			p.KeepIDs = strings.Join(parts, ",")
		}
	}

	return p
}

// keepQuery returns the encoded cat_* query fragment to preserve when clicking
// the page's ?period= or ?chart= links. Empty when no cat_* param was given,
// so default dashboard URLs remain completely clean.
func (p categoryChartParams) keepQuery() string {
	var parts []string
	if p.KeepType != "" {
		parts = append(parts, "cat_type="+p.KeepType)
	}
	if p.KeepPreset != "" {
		parts = append(parts, "cat_chart="+p.KeepPreset)
	}
	if p.KeepIDs != "" {
		parts = append(parts, "cat_ids="+p.KeepIDs)
	}
	return strings.Join(parts, "&")
}

func buildCategoryHistoryURL(path string, period DashboardPreset, keepChart, catChart string, catType CategoryType, catIDs string) string {
	parts := []string{"period=" + string(period)}
	if keepChart != "" {
		parts = append(parts, "chart="+keepChart)
	}
	if catType != "" && catType != CategoryTypeExpense {
		parts = append(parts, "cat_type="+string(catType))
	}
	if catChart != "" {
		parts = append(parts, "cat_chart="+catChart)
	}
	if catIDs != "" {
		parts = append(parts, "cat_ids="+catIDs)
	}
	return path + "?" + strings.Join(parts, "&")
}

func loadCategoryHistory(
	r *http.Request,
	logger *slog.Logger,
	svcs *Services,
	path string,
	pagePeriod DashboardPreset,
	keepChart string,
	params categoryChartParams,
	allCats []Category,
) CategoryHistoryView {
	lang := LangFromRequest(r)
	periods := make([]PeriodOption, 0, len(DashboardPresets()))
	for _, preset := range DashboardPresets() {
		periods = append(periods, PeriodOption{
			Preset: preset,
			Label:  presetLabelLang(lang, preset),
			URL:    buildCategoryHistoryURL(path, pagePeriod, keepChart, string(preset), params.Type, params.KeepIDs),
			Active: preset == params.Preset,
		})
	}

	view := CategoryHistoryView{
		Preset:        params.Preset,
		Type:          params.Type,
		IsIncome:      params.Type == CategoryTypeIncome,
		Periods:       periods,
		ExpenseURL:    buildCategoryHistoryURL(path, pagePeriod, keepChart, params.KeepPreset, CategoryTypeExpense, ""),
		IncomeURL:     buildCategoryHistoryURL(path, pagePeriod, keepChart, params.KeepPreset, CategoryTypeIncome, ""),
		ClearURL:      buildCategoryHistoryURL(path, pagePeriod, keepChart, params.KeepPreset, params.Type, "none"),
		PeriodParam:   string(pagePeriod),
		ChartParam:    keepChart,
		CatChartParam: params.KeepPreset,
		CatTypeParam:  string(params.Type),
	}

	req := CategoryHistoryRequest{
		Preset:      params.Preset,
		Type:        params.Type,
		CategoryIDs: params.CategoryIDs,
		ExplicitIDs: params.ExplicitIDs,
	}

	history, err := svcs.Analytics.CategoryHistory(r.Context(), req)
	if err != nil {
		logger.Error("computing category history", slog.Any("error", err))
		view.ErrorMessage = T(lang, "cat_chart.error")
		return view
	}

	view.Available = true
	view.CurrencyCode = history.BaseCurrencyCode
	view.PeriodFromLabel = shortDate(lang, history.PeriodFrom)
	view.PeriodToLabel = shortDate(lang, history.PeriodTo)
	view.PrevFromLabel = shortDate(lang, history.PreviousFrom)
	view.PrevToLabel = shortDate(lang, history.PreviousTo)
	view.HasPrevious = history.HasPrevious
	view.PeriodTotalFormatted = history.PeriodTotalFormatted
	view.PeriodComplete = history.PeriodComplete
	view.SelectedTotalFormatted = history.SelectedTotalFormatted
	view.SelectedPrevFormatted = history.SelectedPreviousTotalFormatted
	view.SelectedChange = history.SelectedChange
	view.SelectedShare = history.SelectedShare
	view.SelectedComplete = history.SelectedComplete
	view.IncompleteDays = history.IncompleteDays
	view.Series = history.Series
	view.HasSelected = len(history.Series) > 0
	view.ExplicitEmpty = params.ExplicitIDs && len(params.CategoryIDs) == 0

	view.Chart = BuildCategoryHistoryChartLang(history, lang)

	// Build options: all categories with activity first (already sorted by
	// total desc), followed by any active categories of this type with no
	// activity in the period.
	seenOpts := make(map[int64]struct{}, len(history.Categories))
	selectedSet := make(map[int64]struct{}, len(params.CategoryIDs))
	for _, id := range params.CategoryIDs {
		selectedSet[id] = struct{}{}
	}
	var topIDs []string
	for _, c := range history.Categories {
		seenOpts[c.CategoryID] = struct{}{}
		if len(topIDs) < 3 && (c.TotalMinor > 0 || c.PreviousMinor > 0 || c.HasMissing) {
			topIDs = append(topIDs, strconv.FormatInt(c.CategoryID, 10))
		}
		view.Options = append(view.Options, CategoryChartOption{
			CategoryID:     c.CategoryID,
			CategoryName:   c.CategoryName,
			TotalFormatted: c.TotalFormatted,
			Selected:       c.Selected,
			ColorIndex:     c.ColorIndex,
			HasActivity:    c.TotalMinor != 0 || c.PreviousMinor != 0 || c.HasMissing,
			HasMissing:     c.HasMissing,
		})
	}
	for _, c := range allCats {
		if c.Type != params.Type {
			continue
		}
		if _, ok := seenOpts[c.ID]; ok {
			continue
		}
		_, sel := selectedSet[c.ID]
		view.Options = append(view.Options, CategoryChartOption{
			CategoryID:   c.ID,
			CategoryName: c.Name,
			Selected:     sel && params.ExplicitIDs,
			ColorIndex:   -1,
			HasActivity:  false,
		})
	}

	if len(topIDs) > 0 {
		view.TopURL = buildCategoryHistoryURL(path, pagePeriod, keepChart, params.KeepPreset, params.Type, strings.Join(topIDs, ","))
	} else {
		view.TopURL = buildCategoryHistoryURL(path, pagePeriod, keepChart, params.KeepPreset, params.Type, "")
	}

	for _, m := range history.Missing {
		base, quote := ratePair(m.CurrencyCode, history.BaseCurrencyCode)
		isIncome := params.Type == CategoryTypeIncome
		amount := m.ExpenseFormatted
		fromTime := m.ExpenseFrom
		toTime := m.ExpenseTo
		if isIncome {
			amount = m.IncomeFormatted
			fromTime = history.PeriodFrom
			toTime = history.PeriodTo
		}
		if fromTime.IsZero() {
			fromTime = history.PeriodFrom
		}
		if toTime.IsZero() {
			toTime = history.PeriodTo
		}
		view.Missing = append(view.Missing, CategoryHistoryMissing{
			CurrencyCode:     m.CurrencyCode,
			BaseCurrencyCode: history.BaseCurrencyCode,
			AmountFormatted:  amount,
			IsIncome:         isIncome,
			From:             shortDate(lang, fromTime),
			To:               shortDate(lang, toTime),
			SingleDay:        fromTime.Equal(toTime),
			FormURL:          rateFormURL(m.CurrencyCode, history.BaseCurrencyCode, fromTime),
			PairLabel:        base + "/" + quote,
		})
	}

	return view
}
