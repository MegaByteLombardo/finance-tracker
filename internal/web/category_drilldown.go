package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// handleCategoryTransactions serves GET /analytics/category-transactions.
//
// It returns a server-rendered HTML modal/drawer partial when requested via htmx
// (HX-Request: true), and a full page (desktop or mobile layout depending on
// return_to) when navigated to directly.
func handleCategoryTransactions(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()

		req, meta, errMsg := parseCategoryDrilldownQuery(q)
		if errMsg != "" {
			http.Error(w, errMsg, http.StatusBadRequest)
			return
		}

		// When viewing the previous period (e.g. a Recap "sin gasto" category),
		// query the previous bounds while keeping both period links intact.
		queryReq := req
		if meta.showingPrev && meta.hasPrevious {
			queryReq.From = meta.prevFrom
			queryReq.To = meta.prevTo
		}

		drill, err := svcs.Analytics.CategoryTransactions(ctx, queryReq)
		if err != nil {
			if errors.Is(err, ErrInvalidInput) {
				http.Error(w, "Invalid category drill-down parameters", http.StatusBadRequest)
				return
			}
			logger.Error("loading category transactions drill-down", slog.Any("error", err))
			http.Error(w, "No se pudieron cargar los movimientos de la categoría.", http.StatusInternalServerError)
			return
		}

		// If the period has zero rows, look up the category name so the header
		// still names it (and a nonexistent category returns 404).
		if !drill.Other && drill.CategoryName == "" && drill.CategoryID > 0 {
			cat, cerr := svcs.Categories.Get(ctx, drill.CategoryID)
			if errors.Is(cerr, ErrNotFound) || errors.Is(cerr, ErrCategoryNotFound) {
				http.NotFound(w, r)
				return
			}
			if cerr != nil {
				logger.Error("looking up category for drill-down", slog.Any("error", cerr), slog.Int64("category_id", drill.CategoryID))
				http.Error(w, "Failed to load category", http.StatusInternalServerError)
				return
			}
			drill.CategoryName = cat.Name
		}

		drill.HasPrevious = meta.hasPrevious
		drill.CurrentFrom = req.From
		drill.CurrentTo = req.To
		drill.PreviousFrom = meta.prevFrom
		drill.PreviousTo = meta.prevTo
		drill.ShowingPrev = meta.showingPrev && meta.hasPrevious
		drill.ReturnTo = meta.returnTo
		drill.Navigation = MobileNavView{ActiveTab: "inicio"}
		if meta.hasPrevious {
			drill.CurrentURL = buildDrilldownScopeURL(q, "current")
			drill.PreviousURL = buildDrilldownScopeURL(q, "previous")
		}

		if IsHXRequest(r) {
			if err := renderer.RenderPartial(w, r, http.StatusOK, "components/category_drilldown.html", "category_drilldown_modal", drill); err != nil {
				logger.Error("rendering category drill-down modal", slog.Any("error", err))
			}
			return
		}

		lang := LangFromRequest(r)
		title := drill.CategoryName
		if title == "" {
			title = T(lang, "drilldown.category_fallback")
		}
		typeLabel := T(lang, "drilldown.type_expense")
		if drill.IsIncome() {
			typeLabel = T(lang, "drilldown.type_income")
		}
		activeNav := NavDashboard
		if strings.HasPrefix(drill.ReturnTo, "/recap") {
			activeNav = NavRecap
		}
		pageData := PageData{
			Title:     title + " · " + typeLabel,
			ActiveNav: activeNav,
			Data:      drill,
		}
		if strings.HasPrefix(drill.ReturnTo, "/mobile") {
			if err := renderer.RenderMobilePage(w, r, http.StatusOK, "mobile/category_transactions.html", pageData); err != nil {
				logger.Error("rendering mobile category drill-down page", slog.Any("error", err))
			}
			return
		}
		if err := renderer.RenderPage(w, r, http.StatusOK, "analytics/category_transactions.html", pageData); err != nil {
			logger.Error("rendering category drill-down page", slog.Any("error", err))
		}
	}
}

type drilldownQueryMeta struct {
	hasPrevious bool
	prevFrom    time.Time
	prevTo      time.Time
	showingPrev bool
	returnTo    string
}

func parseCategoryDrilldownQuery(q url.Values) (CategoryDrilldownRequest, drilldownQueryMeta, string) {
	var (
		req  CategoryDrilldownRequest
		meta drilldownQueryMeta
	)

	// Flow type: strictly INCOME or EXPENSE (TD-045).
	rawType := strings.ToUpper(strings.TrimSpace(q.Get("type")))
	switch TransactionType(rawType) {
	case TransactionTypeIncome:
		req.FlowType = TransactionTypeIncome
	case TransactionTypeExpense:
		req.FlowType = TransactionTypeExpense
	default:
		return req, meta, "Invalid type parameter: expected INCOME or EXPENSE."
	}

	// Category selection: either other=1 (with optional exclude list) or positive category_id.
	if strings.TrimSpace(q.Get("other")) == "1" {
		req.Other = true
		if rawExclude := strings.TrimSpace(q.Get("exclude")); rawExclude != "" {
			for _, part := range strings.Split(rawExclude, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				id, err := strconv.ParseInt(part, 10, 64)
				if err != nil || id <= 0 {
					return req, meta, "Invalid exclude parameter."
				}
				req.ExcludeIDs = append(req.ExcludeIDs, id)
			}
		}
	} else {
		rawID := strings.TrimSpace(q.Get("category_id"))
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 {
			return req, meta, "Invalid category_id parameter."
		}
		req.CategoryID = id
	}

	// Date bounds (inclusive YYYY-MM-DD).
	from, err := time.Parse(time.DateOnly, strings.TrimSpace(q.Get("from")))
	if err != nil {
		return req, meta, "Invalid from date parameter."
	}
	to, err := time.Parse(time.DateOnly, strings.TrimSpace(q.Get("to")))
	if err != nil {
		return req, meta, "Invalid to date parameter."
	}
	if to.Before(from) {
		return req, meta, "The to date cannot be before the from date."
	}
	req.From = from
	req.To = to

	// Optional previous period bounds (used by Recap to inspect "sin gasto" / "sin ingreso").
	rawPrevFrom := strings.TrimSpace(q.Get("prev_from"))
	rawPrevTo := strings.TrimSpace(q.Get("prev_to"))
	if rawPrevFrom != "" && rawPrevTo != "" {
		pf, perr1 := time.Parse(time.DateOnly, rawPrevFrom)
		pt, perr2 := time.Parse(time.DateOnly, rawPrevTo)
		if perr1 != nil || perr2 != nil || pt.Before(pf) {
			return req, meta, "Invalid previous period date parameters."
		}
		meta.hasPrevious = true
		meta.prevFrom = pf
		meta.prevTo = pt
	}

	if strings.EqualFold(strings.TrimSpace(q.Get("scope")), "previous") {
		meta.showingPrev = true
	}

	meta.returnTo = safeReturn(strings.TrimSpace(q.Get("return_to")), "/")
	return req, meta, ""
}

func buildDrilldownScopeURL(q url.Values, scope string) string {
	copyQ := make(url.Values, len(q)+1)
	for k, v := range q {
		vals := make([]string, len(v))
		copy(vals, v)
		copyQ[k] = vals
	}
	copyQ.Set("scope", scope)
	return "/analytics/category-transactions?" + copyQ.Encode()
}
