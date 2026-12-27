package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Lang identifies a supported UI language.
type Lang string

const (
	// LangES is Spanish (default).
	LangES Lang = "es"
	// LangEN is English.
	LangEN Lang = "en"

	// DefaultLang is the language used when no cookie or query preference is set.
	DefaultLang = LangES

	langCookieName   = "ft_lang"
	langCookieMaxAge = 365 * 24 * 60 * 60 // 1 year
)

type langContextKey struct{}

// ParseLang normalises and validates a language code.
func ParseLang(raw string) (Lang, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(LangES):
		return LangES, true
	case string(LangEN):
		return LangEN, true
	default:
		return DefaultLang, false
	}
}

// LangFromContext reads the UI language from ctx, falling back to DefaultLang.
func LangFromContext(ctx context.Context) Lang {
	if ctx == nil {
		return DefaultLang
	}
	if l, ok := ctx.Value(langContextKey{}).(Lang); ok {
		if valid, ok := ParseLang(string(l)); ok {
			return valid
		}
	}
	return DefaultLang
}

// WithLang returns a child context carrying lang.
func WithLang(ctx context.Context, lang Lang) context.Context {
	return context.WithValue(ctx, langContextKey{}, lang)
}

// LangFromRequest resolves the language from ?lang=, then the ft_lang cookie,
// then the request context, and finally DefaultLang.
func LangFromRequest(r *http.Request) Lang {
	if r == nil {
		return DefaultLang
	}
	if raw := r.URL.Query().Get("lang"); raw != "" {
		if l, ok := ParseLang(raw); ok {
			return l
		}
	}
	if c, err := r.Cookie(langCookieName); err == nil {
		if l, ok := ParseLang(c.Value); ok {
			return l
		}
	}
	return LangFromContext(r.Context())
}

func setLangCookie(w http.ResponseWriter, lang Lang) {
	http.SetCookie(w, &http.Cookie{
		Name:     langCookieName,
		Value:    string(lang),
		Path:     "/",
		MaxAge:   langCookieMaxAge,
		SameSite: http.SameSiteLaxMode,
	})
}

// langMiddleware resolves the active language from the ft_lang cookie (or an
// explicit ?lang=es|en override, which also persists the cookie) and stores it
// on the request context.
func langMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := DefaultLang
		if c, err := r.Cookie(langCookieName); err == nil {
			if l, ok := ParseLang(c.Value); ok {
				lang = l
			}
		}
		if raw := r.URL.Query().Get("lang"); raw != "" {
			if l, ok := ParseLang(raw); ok {
				lang = l
				setLangCookie(w, lang)
			}
		}
		next.ServeHTTP(w, r.WithContext(WithLang(r.Context(), lang)))
	})
}

// handleSetLanguage handles GET /lang, POST /lang and POST /settings/language.
// It stores the selected language in the ft_lang cookie and redirects back to a
// safe local path.
func handleSetLanguage() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw := r.FormValue("lang")
		if raw == "" {
			raw = r.URL.Query().Get("lang")
		}
		lang, ok := ParseLang(raw)
		if !ok {
			lang = LangFromRequest(r)
		} else {
			setLangCookie(w, lang)
		}

		// Choose the safest local redirect target: explicit return_to, then
		// Referer path (if same origin), then "/".
		target := safeReturn(r.FormValue("return_to"), "")
		if target == "" {
			target = safeReturn(r.URL.Query().Get("return_to"), "")
		}
		if target == "" {
			if ref := r.Referer(); ref != "" {
				target = sameOriginPath(r, ref)
			}
		}
		target = safeReturn(target, "/")
		// Strip any stale ?lang= query parameter so future switches work cleanly.
		target = stripQueryParam(target, "lang")
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

func sameOriginPath(r *http.Request, ref string) string {
	// Only accept relative paths or URLs matching r.Host.
	if strings.HasPrefix(ref, "/") {
		return safeReturn(ref, "")
	}
	u, err := http.NewRequest(http.MethodGet, ref, nil)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(u.URL.Host, r.Host) {
		return ""
	}
	return safeReturn(u.URL.RequestURI(), "")
}

func stripQueryParam(rawURL, key string) string {
	base, query, hasQuery := strings.Cut(rawURL, "?")
	if !hasQuery {
		return rawURL
	}
	parts := strings.Split(query, "&")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		k, _, _ := strings.Cut(p, "=")
		if k == key {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return base
	}
	return base + "?" + strings.Join(kept, "&")
}

// T looks up a localized UI message by key for lang.
// Missing keys fall back to Spanish, then to the key itself.
func T(lang Lang, key string) string {
	if lang == LangEN {
		if v, ok := enMessages[key]; ok {
			return v
		}
	}
	if v, ok := esMessages[key]; ok {
		return v
	}
	if v, ok := enMessages[key]; ok {
		return v
	}
	return key
}

// Tf formats a localized UI message by key with fmt.Sprintf arguments.
func Tf(lang Lang, key string, args ...any) string {
	return fmt.Sprintf(T(lang, key), args...)
}

func reqT(r *http.Request, key string) string {
	return T(LangFromRequest(r), key)
}

func reqTf(r *http.Request, key string, args ...any) string {
	return Tf(LangFromRequest(r), key, args...)
}

// ---------------------------------------------------------------------------
// Localized date & calendar helpers
// ---------------------------------------------------------------------------

var (
	enMonths      = [...]string{"", "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	enShortMonths = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	enWeekdays    = [...]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	enDays        = [...]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
)

func monthName(lang Lang, m time.Month) string {
	if m < time.January || m > time.December {
		return ""
	}
	if lang == LangEN {
		return enMonths[m]
	}
	return spanishMonths[m]
}

func monthShort(lang Lang, m time.Month) string {
	if m < time.January || m > time.December {
		return ""
	}
	if lang == LangEN {
		return enShortMonths[m-1]
	}
	return spanishShortMonths[m-1]
}

func weekdayShort(lang Lang, wd time.Weekday) string {
	if lang == LangEN {
		return enWeekdays[wd]
	}
	return spanishWeekdays[wd]
}

func weekdayLong(lang Lang, wd time.Weekday) string {
	if lang == LangEN {
		return enDays[wd]
	}
	return spanishDays[wd]
}

// shortDate formats a calendar date without shifting timezones:
// ES: "5 oct 2026", EN: "Oct 5, 2026".
func shortDate(lang Lang, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if lang == LangEN {
		return enShortMonths[t.Month()-1] + " " + strconv.Itoa(t.Day()) + ", " + strconv.Itoa(t.Year())
	}
	return shortSpanishDate(t)
}

func displayDate(lang Lang, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if lang == LangEN {
		return t.Format("Jan 02, 2006")
	}
	return shortSpanishDate(t)
}

func formatDateLong(lang Lang, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.In(economicLocation)
	if lang == LangEN {
		return fmt.Sprintf("%s, %s %d", enDays[t.Weekday()], enMonths[t.Month()], t.Day())
	}
	return fmt.Sprintf("%s, %d de %s", spanishDays[t.Weekday()], t.Day(), spanishMonths[t.Month()])
}

func formatDateHeading(lang Lang, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now().In(economicLocation)
	tEcon := t.In(economicLocation)
	day := tEcon.Day()
	isToday := tEcon.Year() == now.Year() && tEcon.YearDay() == now.YearDay()
	isYesterday := tEcon.Year() == now.Year() && tEcon.YearDay() == now.YearDay()-1

	if lang == LangEN {
		month := enMonths[tEcon.Month()]
		if isToday {
			return fmt.Sprintf("Today, %s %d", month, day)
		}
		if isYesterday {
			return fmt.Sprintf("Yesterday, %s %d", month, day)
		}
		if tEcon.Year() == now.Year() {
			return fmt.Sprintf("%s %d", month, day)
		}
		return fmt.Sprintf("%s %d, %d", month, day, tEcon.Year())
	}
	return formatDateHeadingSpanish(t)
}

func greetingForHour(lang Lang, hour int) string {
	switch {
	case hour >= 5 && hour < 12:
		return T(lang, "mobile.greeting.morning")
	case hour >= 12 && hour < 19:
		return T(lang, "mobile.greeting.afternoon")
	default:
		return T(lang, "mobile.greeting.evening")
	}
}

// ---------------------------------------------------------------------------
// Localized domain/enum label helpers
// ---------------------------------------------------------------------------

func accountTypeLabelLang(lang Lang, t any) string {
	switch fmt.Sprintf("%v", t) {
	case string(AccountTypeBank):
		return T(lang, "enum.account_type.BANK")
	case string(AccountTypeCash):
		return T(lang, "enum.account_type.CASH")
	case string(AccountTypeWallet):
		return T(lang, "enum.account_type.WALLET")
	case string(AccountTypeOther):
		return T(lang, "enum.account_type.OTHER")
	case string(AccountTypeCreditCard):
		return T(lang, "enum.account_type.CREDIT_CARD")
	default:
		return fmt.Sprintf("%v", t)
	}
}

func accountTypeFriendlyLabelLang(lang Lang, acct Account) string {
	switch acct.Type {
	case AccountTypeBank:
		if acct.Subtype != nil {
			if *acct.Subtype == AccountSubtypeChecking {
				return T(lang, "enum.account_subtype.CHECKING")
			}
			if *acct.Subtype == AccountSubtypeSavings {
				return T(lang, "enum.account_subtype.SAVINGS")
			}
		}
		return T(lang, "enum.account_type.BANK_FULL")
	case AccountTypeCash:
		return T(lang, "enum.account_type.CASH")
	case AccountTypeWallet:
		return T(lang, "enum.account_type.WALLET_FULL")
	case AccountTypeCreditCard:
		return T(lang, "enum.account_type.CREDIT_CARD")
	default:
		return T(lang, "enum.account_type.ACCOUNT")
	}
}

func accountSubtypeLabelLang(lang Lang, sub any) string {
	switch fmt.Sprintf("%v", sub) {
	case string(AccountSubtypeChecking):
		return T(lang, "accounts.subtype_checking")
	case string(AccountSubtypeSavings):
		return T(lang, "accounts.subtype_savings")
	default:
		return fmt.Sprintf("%v", sub)
	}
}

func chargeKindLabelLang(lang Lang, kind string) string {
	switch kind {
	case "INTEREST":
		return T(lang, "enum.charge_kind.INTEREST")
	case "FEE":
		return T(lang, "enum.charge_kind.FEE")
	case "PENALTY":
		return T(lang, "enum.charge_kind.PENALTY")
	default:
		return kind
	}
}

func refundPolicyLabelLang(lang Lang, policy string) string {
	switch policy {
	case "NEXT_STATEMENT":
		return T(lang, "enum.refund_policy.NEXT_STATEMENT")
	case "REDUCES_BILLED":
		return T(lang, "enum.refund_policy.REDUCES_BILLED")
	default:
		return policy
	}
}

func limitReasonLabelLang(lang Lang, reason string) string {
	switch reason {
	case "INITIAL":
		return T(lang, "enum.limit_reason.INITIAL")
	case "INCREASE":
		return T(lang, "enum.limit_reason.INCREASE")
	case "DECREASE":
		return T(lang, "enum.limit_reason.DECREASE")
	case "INDEXATION":
		return T(lang, "enum.limit_reason.INDEXATION")
	case "CORRECTION":
		return T(lang, "enum.limit_reason.CORRECTION")
	default:
		return reason
	}
}

func denominationLabelLang(lang Lang, denom string) string {
	switch denom {
	case "NOMINAL":
		return T(lang, "enum.denomination.NOMINAL")
	case "INDEXED":
		return T(lang, "enum.denomination.INDEXED")
	default:
		return denom
	}
}

func cardCycleStatusLabelLang(lang Lang, status string) string {
	switch status {
	case CardCycleOpen:
		return T(lang, "enum.card_cycle.OPEN")
	case CardCyclePaid:
		return T(lang, "enum.card_cycle.PAID")
	case CardCycleOverdue:
		return T(lang, "enum.card_cycle.OVERDUE")
	case CardCycleMinimumMet:
		return T(lang, "enum.card_cycle.MINIMUM_MET")
	case CardCycleDueUnknown:
		return T(lang, "enum.card_cycle.DUE_UNKNOWN")
	case CardCyclePartiallyPaid:
		return T(lang, "enum.card_cycle.PARTIALLY_PAID")
	case CardCycleBilled:
		return T(lang, "enum.card_cycle.BILLED")
	default:
		return status
	}
}

func cardAllocationLabelLang(lang Lang, target string) string {
	switch target {
	case "OVERDUE":
		return T(lang, "enum.card_alloc.OVERDUE")
	case "MINIMUM":
		return T(lang, "enum.card_alloc.MINIMUM")
	case "BILLED":
		return T(lang, "enum.card_alloc.BILLED")
	case "PREPAID":
		return T(lang, "enum.card_alloc.PREPAID")
	case "CREDIT_BALANCE":
		return T(lang, "enum.card_alloc.CREDIT_BALANCE")
	default:
		return target
	}
}

func rateSourceLabelLang(lang Lang, src RateSource) string {
	switch src {
	case RateSourceManual:
		return T(lang, "enum.rate_source.MANUAL")
	case RateSourceBCVOfficial:
		return T(lang, "enum.rate_source.BCV_OFFICIAL")
	default:
		return string(src)
	}
}

func rateMethodLabelLang(lang Lang, method RateMethod) string {
	switch method {
	case RateMethodIdentity:
		return T(lang, "enum.rate_method.IDENTITY")
	case RateMethodDirect:
		return T(lang, "enum.rate_method.DIRECT")
	case RateMethodInverted:
		return T(lang, "enum.rate_method.INVERTED")
	case RateMethodCross:
		return T(lang, "enum.rate_method.CROSS")
	default:
		return string(method)
	}
}

func exchangeLabelLang(lang Lang, d *ExchangeDetail) string {
	if d == nil {
		return T(lang, "enum.exchange.generic")
	}
	switch {
	case d.IsPurchaseOf("USD"):
		return T(lang, "enum.exchange.buy_usd")
	case d.IsSaleOf("USD"):
		return T(lang, "enum.exchange.sell_usd")
	default:
		return d.SourceCurrencyCode + " → " + d.DestinationCurrencyCode
	}
}

func presetLabelLang(lang Lang, p DashboardPreset) string {
	if p == DashboardPresetAll {
		return T(lang, "period.all")
	}
	return string(p)
}

func presetDescLang(lang Lang, p DashboardPreset) string {
	switch p {
	case DashboardPreset7D:
		return T(lang, "period.7d_desc")
	case DashboardPreset30D:
		return T(lang, "period.30d_desc")
	case DashboardPreset90D:
		return T(lang, "period.90d_desc")
	case DashboardPreset1Y:
		return T(lang, "period.1y_desc")
	case DashboardPresetAll:
		return T(lang, "period.all_desc")
	default:
		return string(p)
	}
}

func changeUnavailableLang(lang Lang, c Change) string {
	switch c.Reason {
	case ChangeReasonIncomplete:
		return T(lang, "change.unavailable_incomplete")
	case ChangeReasonNoPreviousPeriod:
		return T(lang, "change.unavailable_no_prev")
	default:
		return ""
	}
}

func spendingChangeUnavailableLang(lang Lang, s Spending) string {
	if s.Change.Reason == ChangeReasonIncomplete {
		return T(lang, "change.spending_unavailable_incomplete")
	}
	return changeUnavailableLang(lang, s.Change)
}

func recapGranularityLabelLang(lang Lang, g RecapGranularity) string {
	if g == RecapWeek {
		return T(lang, "recap.granularity.week")
	}
	return T(lang, "recap.granularity.month")
}

func recapGranularityNounLang(lang Lang, g RecapGranularity) string {
	if g == RecapWeek {
		return T(lang, "recap.noun.week")
	}
	return T(lang, "recap.noun.month")
}

func recapTitleLang(lang Lang, r Recap) string {
	if r.Granularity == RecapWeek {
		return Tf(lang, "recap.title_week", shortDate(lang, r.PeriodFrom), shortDate(lang, r.FullTo))
	}
	m := monthName(lang, r.PeriodFrom.Month())
	if len(m) > 0 {
		m = strings.ToUpper(m[:1]) + m[1:]
	}
	return m + " " + strconv.Itoa(r.PeriodFrom.Year())
}

func recapIndicatorLabelLang(lang Lang, i Indicator) string {
	switch i.Key {
	case IndicatorNetWorth:
		return T(lang, "recap.ind.net_worth.label")
	case IndicatorNetCashFlow:
		return T(lang, "recap.ind.net_cash_flow.label")
	case IndicatorExpenses:
		return T(lang, "recap.ind.expenses.label")
	case IndicatorSavingsRate:
		return T(lang, "recap.ind.savings_rate.label")
	default:
		return string(i.Key)
	}
}

func recapIndicatorRuleLang(lang Lang, i Indicator) string {
	switch i.Key {
	case IndicatorNetWorth:
		return T(lang, "recap.ind.net_worth.rule")
	case IndicatorNetCashFlow:
		return T(lang, "recap.ind.net_cash_flow.rule")
	case IndicatorExpenses:
		return T(lang, "recap.ind.expenses.rule")
	case IndicatorSavingsRate:
		return T(lang, "recap.ind.savings_rate.rule")
	default:
		return ""
	}
}

func recapIndicatorVerdictLang(lang Lang, i Indicator) string {
	if i.Verdict == VerdictUnavailable {
		return T(lang, "recap.verdict.unavailable")
	}
	sign := i.Change.AmountMinor
	if i.IsPoints() {
		sign = i.Points.BasisPoints
	}
	switch {
	case sign > 0:
		return T(lang, "recap.verdict.up")
	case sign < 0:
		return T(lang, "recap.verdict.down")
	default:
		return T(lang, "recap.verdict.same")
	}
}

func recapHelpLang(lang Lang, r Recap, key string) RecapHelp {
	base := r.BaseCurrencyCode
	h := RecapHelp{ID: "recap-help-" + key}
	switch key {
	case "net-worth":
		h.Title = T(lang, "recap.help.net_worth.title")
		h.Text = Tf(lang, "recap.help.net_worth.text", base)
	case "indicators":
		h.Title = T(lang, "recap.help.indicators.title")
		h.Text = T(lang, "recap.help.indicators.text")
	case "cash-flow":
		h.Title = T(lang, "recap.help.cash_flow.title")
		h.Text = Tf(lang, "recap.help.cash_flow.text", base)
	case "income":
		h.Title = T(lang, "recap.help.income.title")
		h.Text = T(lang, "recap.help.income.text")
	case "expenses":
		h.Title = T(lang, "recap.help.expenses.title")
		h.Text = T(lang, "recap.help.expenses.text")
	case "net-cash-flow":
		h.Title = T(lang, "recap.help.net_cash_flow.title")
		h.Text = T(lang, "recap.help.net_cash_flow.text")
	case "savings-rate":
		h.Title = T(lang, "recap.help.savings_rate.title")
		h.Text = T(lang, "recap.help.savings_rate.text")
	case "daily-expense":
		h.Title = T(lang, "recap.help.daily_expense.title")
		h.Text = T(lang, "recap.help.daily_expense.text")
	case "accounts":
		h.Title = T(lang, "recap.help.accounts.title")
		h.Text = Tf(lang, "recap.help.accounts.text", base)
	case "expenses-up":
		h.Title = T(lang, "recap.help.expenses_up.title")
		h.Text = T(lang, "recap.help.expenses_up.text")
	case "expenses-down":
		h.Title = T(lang, "recap.help.expenses_down.title")
		h.Text = T(lang, "recap.help.expenses_down.text")
	case "expense-categories":
		h.Title = T(lang, "recap.help.expense_categories.title")
		h.Text = T(lang, "recap.help.expense_categories.text")
	case "income-categories":
		h.Title = T(lang, "recap.help.income_categories.title")
		h.Text = Tf(lang, "recap.help.income_categories.text", base)
	case "top-expenses":
		h.Title = T(lang, "recap.help.top_expenses.title")
		h.Text = Tf(lang, "recap.help.top_expenses.text", base)
	default:
		return RecapHelp{}
	}
	return h
}

func recapIndicatorHelpLang(lang Lang, r Recap, i Indicator) RecapHelp {
	h := recapHelpLang(lang, r, i.helpKey())
	if h.Text != "" {
		h.ID = "recap-help-indicator-" + i.helpKey()
	}
	return h
}

func tickerCatalogueLang(lang Lang) []TickerCatalogueEntry {
	return []TickerCatalogueEntry{
		{"NWTH", T(lang, "ticker.cat.NWTH.label"), T(lang, "ticker.cat.NWTH.desc")},
		{"DEBT", T(lang, "ticker.cat.DEBT.label"), T(lang, "ticker.cat.DEBT.desc")},
		{"CFLOW", T(lang, "ticker.cat.CFLOW.label"), T(lang, "ticker.cat.CFLOW.desc")},
		{"SRATE", T(lang, "ticker.cat.SRATE.label"), T(lang, "ticker.cat.SRATE.desc")},
		{"BURN", T(lang, "ticker.cat.BURN.label"), T(lang, "ticker.cat.BURN.desc")},
		{"FX", T(lang, "ticker.cat.FX.label"), T(lang, "ticker.cat.FX.desc")},
		{"CASH", T(lang, "ticker.cat.CASH.label"), T(lang, "ticker.cat.CASH.desc")},
		{"FUND", T(lang, "ticker.cat.FUND.label"), T(lang, "ticker.cat.FUND.desc")},
		{"CAT", T(lang, "ticker.cat.CAT.label"), T(lang, "ticker.cat.CAT.desc")},
		{"TX", T(lang, "ticker.cat.TX.label"), T(lang, "ticker.cat.TX.desc")},
	}
}

func cardMovementLabelLang(lang Lang, kind string, fallback string) string {
	switch kind {
	case CardMovementPurchase:
		return T(lang, "cards.mov.purchase")
	case CardMovementRefund:
		return T(lang, "cards.mov.refund")
	case CardMovementOtherCredit:
		return T(lang, "cards.mov.other_credit")
	case CardMovementOpening:
		return T(lang, "cards.mov.opening")
	case CardMovementIndexAdjustment:
		return T(lang, "cards.mov.index_adjustment")
	case "INTEREST", "FEE", "PENALTY":
		return chargeKindLabelLang(lang, kind)
	default:
		if lang == LangEN {
			if strings.HasPrefix(fallback, "Pago desde ") {
				return "Payment from " + strings.TrimPrefix(fallback, "Pago desde ")
			}
			if strings.HasPrefix(fallback, "Avance de efectivo a ") {
				return "Cash advance to " + strings.TrimPrefix(fallback, "Avance de efectivo a ")
			}
			if strings.HasPrefix(fallback, "Pago en ") {
				rest := strings.TrimPrefix(fallback, "Pago en ")
				rest = strings.Replace(rest, " desde ", " from ", 1)
				return "Payment in " + rest
			}
			if strings.HasPrefix(fallback, "Cambio hacia ") {
				return "Exchange to " + strings.TrimPrefix(fallback, "Cambio hacia ")
			}
		}
		return fallback
	}
}

func cardRoleLabelLang(lang Lang, role string, fallback string) string {
	switch role {
	case "PAYMENT":
		return T(lang, "cards.role.PAYMENT")
	case "REFUND":
		return T(lang, "cards.role.REFUND")
	case "OPENING":
		return T(lang, "cards.role.OPENING")
	case "PURCHASE":
		return T(lang, "cards.role.PURCHASE")
	case "CHARGE":
		return T(lang, "cards.role.CHARGE")
	case "INDEX_ADJUSTMENT":
		return T(lang, "cards.role.INDEX_ADJUSTMENT")
	case "CASH_ADVANCE":
		return T(lang, "cards.role.CASH_ADVANCE")
	case "OTHER_CREDIT":
		return T(lang, "cards.role.OTHER_CREDIT")
	case "OTHER_OUTFLOW":
		return T(lang, "cards.role.OTHER_OUTFLOW")
	default:
		if lang == LangEN {
			switch fallback {
			case "Pago":
				return "Payment"
			case "Devolución":
				return "Refund"
			case "Consumo o cargo":
				return "Purchase or charge"
			case "Abono":
				return "Credit"
			}
		}
		return fallback
	}
}

func savingsStatusLabelLang(lang Lang, status string, confirmation string, fallback string) string {
	if lang == LangES && fallback != "" {
		return fallback
	}
	if status == "OPEN" {
		if confirmation != "" {
			switch confirmation {
			case "UNCONFIRMED", "Pendiente de confirmar":
				return T(lang, "savings.confirm.UNCONFIRMED")
			case "PARTIAL", "Confirmada en parte":
				return T(lang, "savings.confirm.PARTIAL")
			case "CONFIRMED", "Confirmada":
				return T(lang, "savings.confirm.CONFIRMED")
			case "OVERCONFIRMED", "Sobreconfirmada":
				return T(lang, "savings.confirm.OVERCONFIRMED")
			}
		}
		if fallback != "" {
			switch fallback {
			case "Pendiente de confirmar":
				return T(lang, "savings.confirm.UNCONFIRMED")
			case "Confirmada en parte":
				return T(lang, "savings.confirm.PARTIAL")
			case "Confirmada":
				return T(lang, "savings.confirm.CONFIRMED")
			case "Sobreconfirmada":
				return T(lang, "savings.confirm.OVERCONFIRMED")
			}
		}
	}
	switch status {
	case "OPEN":
		return T(lang, "savings.status.OPEN")
	case "PENDING_VALUATION":
		return T(lang, "savings.status.PENDING_VALUATION")
	case "DISMISSED":
		return T(lang, "savings.status.DISMISSED")
	case "SUPERSEDED":
		return T(lang, "savings.status.SUPERSEDED")
	case "INVALIDATED":
		if lang == LangEN {
			return "Invalidated"
		}
		return "Anulada"
	case "NOT_ELIGIBLE":
		return T(lang, "savings.status.NOT_ELIGIBLE")
	default:
		return fallback
	}
}

func savingsSyncActionLabelLang(lang Lang, action string, fallback string) string {
	switch action {
	case "CREATE":
		return T(lang, "savings.sync.action.CREATE")
	case "UPDATE":
		return T(lang, "savings.sync.action.UPDATE")
	case "SUPERSEDE":
		return T(lang, "savings.sync.action.SUPERSEDE")
	case "NOOP":
		return T(lang, "savings.sync.action.NOOP")
	case "SKIP_CONFIRMED":
		return T(lang, "savings.sync.action.SKIP_CONFIRMED")
	case "SKIP_DISMISSED":
		return T(lang, "savings.sync.action.SKIP_DISMISSED")
	case "SKIP_OVERRIDE":
		return T(lang, "savings.sync.action.SKIP_OVERRIDE")
	default:
		return fallback
	}
}

func savingsGoalStatusLabelLang(lang Lang, status string, fallback string) string {
	switch status {
	case "ACTIVE":
		return T(lang, "savings.goal.status.ACTIVE")
	case "PAUSED":
		return T(lang, "savings.goal.status.PAUSED")
	case "COMPLETED":
		return T(lang, "savings.goal.status.COMPLETED")
	case "CANCELLED":
		return T(lang, "savings.goal.status.CANCELLED")
	default:
		return fallback
	}
}

func savingsPendingLabelLang(lang Lang, s SavingsSuggestion) string {
	if lang == LangES || s.PendingLabel == "" {
		return s.PendingLabel
	}
	// Translate common adapter-formatted pending messages for EN.
	out := s.PendingLabel
	out = strings.Replace(out, "Falta la tasa ", "Missing rate ", 1)
	out = strings.Replace(out, "Su fecha (", "Its date (", 1)
	out = strings.Replace(out, ") es futura", ") is in the future", 1)
	out = strings.Replace(out, " para valorar este ingreso", " to value this income", 1)
	return out
}

func cardWarningTextLang(lang Lang, w CardWarningView) string {
	if lang == LangES {
		return w.Text
	}
	out := w.Text
	switch w.Kind {
	case "ASSERTION_BEFORE_MOVEMENT":
		return "A movement was assigned to a statement that closed before the movement date."
	case "ASSERTION_ORPHAN":
		return "There is an assertion pointing to a movement that no longer belongs to this card."
	case "THRESHOLDS_CLAMPED":
		return "The statement total was below zero or the minimum exceeded the billed amount; thresholds were clamped."
	default:
		return out
	}
}

func mobileOperationShapeLang(lang Lang, opType string) MobileOperationShape {
	shapes := mobileOperationShapes()
	shape, known := shapes[opType]
	if !known {
		opType = "EXPENSE"
		shape = shapes[opType]
	}
	switch opType {
	case "INCOME":
		shape.OriginLabel = T(lang, "mobile.op.origin_income")
		shape.SubmitLabel = T(lang, "mobile.op.submit_income")
	case "TRANSFER":
		shape.OriginLabel = T(lang, "mobile.op.origin_transfer")
		shape.SubmitLabel = T(lang, "mobile.op.submit_transfer")
	case "FX_EXCHANGE":
		shape.OriginLabel = T(lang, "mobile.op.origin_exchange")
		shape.SubmitLabel = T(lang, "mobile.op.submit_exchange")
	default:
		shape.OriginLabel = T(lang, "mobile.op.origin_expense")
		shape.SubmitLabel = T(lang, "mobile.op.submit_expense")
	}
	return shape
}

func operationErrorHintLang(lang Lang, msg string) string {
	if lang == LangES {
		return msg
	}
	// Translate known Spanish fallback texts coming from domain/adapter layers.
	return msg
}

// savingsHelpLang returns localized title & body for a savings help popover.
func savingsHelpLang(lang Lang, key string) RecapHelp {
	if lang != LangEN {
		return SavingsHelp(key)
	}
	h := RecapHelp{ID: "savings-help-" + key}
	switch key {
	case "policy-rate":
		h.Title = "Target savings rate"
		h.Text = "The percentage of each eligible income you aim to save. It is not the recap's savings rate, which measures what actually remained between income and expenses. Changing it never alters suggestions for incomes dated before the change."
	case "eligible-income":
		h.Title = "Eligible income"
		h.Text = "The month's incomes used to calculate savings, converted to USD at each income's date rate. Excludes transfers, currency exchanges, opening balances, and any excluded categories or incomes."
	case "suggested":
		h.Title = "Suggested savings"
		h.Text = "What your policy recommends setting aside from each income. It is a target, not reserved money: it moves no balance and does not change net worth."
	case "open":
		h.Title = "Pending confirmation"
		h.Text = "What remains unconfirmed from non-dismissed suggestions. Confirming means reserving USD from a USD account against the suggestion, in full or in part."
	case "pending-valuation":
		h.Title = "Unvalued"
		h.Text = "Incomes in another currency that still lack a rate on their date, or whose date has not arrived yet. Their savings are neither estimated nor counted as zero: they are valued once the rate exists."
	case "rate-changed":
		h.Title = "Rate corrected"
		h.Text = "The rate in force on the income's date is no longer the one used when suggesting (a BCV correction or a manual rate). The suggestion does not change on its own; you can revalue it."
	case "confirmed":
		h.Title = "Confirmed savings"
		h.Text = "What you actually set aside against suggestions for the month's incomes, whenever you did it. The percentage compares confirmed to suggested; it is not fund growth."
	case "fund":
		h.Title = "Savings fund"
		h.Text = "Dollars marked as savings inside your USD accounts. It is not a new account: the money stays where it is and your net worth does not change. Every reserve is backed by an account balance."
	case "free":
		h.Title = "Free USD"
		h.Text = "Balance of your USD accounts minus what is reserved in each. This is what you can still reserve."
	case "overallocated":
		h.Title = "Overallocated"
		h.Text = "Reserved dollars no longer backed by the account balance due to a later expense or transfer. Nothing adjusts automatically: release or move reserves when you decide."
	case "fund-movement":
		h.Title = "Fund movement"
		h.Text = "Gross contributions (everything reserved in the month, with or without a suggestion), withdrawals (released or spent), and their difference, by each operation's date. Not investment return or net worth growth."
	case "sync":
		h.Title = "Sync"
		h.Text = "Incomes whose suggestion is missing, outdated, or no longer applies — for example after setting a retroactive start date or excluding a category. Nothing changes until you confirm."
	default:
		return RecapHelp{}
	}
	return h
}

// localizePageTitle translates handler-provided PageData.Title strings into the
// active request language so browser <title> tabs are consistently localized.
func localizePageTitle(lang Lang, title string) string {
	if title == "" {
		return ""
	}
	pairs := []struct{ es, en string }{
		{"Panel", "Dashboard"},
		{"Dashboard", "Dashboard"},
		{"Resumen", "Recap"},
		{"Recap", "Recap"},
		{"Cuentas", "Accounts"},
		{"Accounts", "Accounts"},
		{"Crear cuenta", "Create Account"},
		{"Create Account", "Create Account"},
		{"Editar cuenta", "Edit Account"},
		{"Edit Account", "Edit Account"},
		{"Tarjetas", "Credit Cards"},
		{"Nueva tarjeta", "New Credit Card"},
		{"Registrar estado de cuenta", "Record Statement"},
		{"Corregir estado de cuenta", "Correct Statement"},
		{"Conciliación", "Reconciliation"},
		{"Categorías", "Categories"},
		{"Categories", "Categories"},
		{"Crear categoría", "Create Category"},
		{"Create Category", "Create Category"},
		{"Editar categoría", "Edit Category"},
		{"Edit Category", "Edit Category"},
		{"Métodos de pago", "Payment Methods"},
		{"Payment Methods", "Payment Methods"},
		{"Nuevo método de pago", "New Payment Method"},
		{"New Payment Method", "New Payment Method"},
		{"Editar método de pago", "Edit Payment Method"},
		{"Edit Payment Method", "Edit Payment Method"},
		{"Transacciones", "Transactions"},
		{"Transactions", "Transactions"},
		{"Registrar transacción", "Record Transaction"},
		{"Record Transaction", "Record Transaction"},
		{"Editar transacción", "Edit Transaction"},
		{"Edit Transaction", "Edit Transaction"},
		{"Editar saldo inicial", "Edit Opening Balance"},
		{"Edit Opening Balance", "Edit Opening Balance"},
		{"Nueva transferencia interna", "New Internal Transfer"},
		{"New Internal Transfer", "New Internal Transfer"},
		{"Editar transferencia", "Edit Transfer"},
		{"Edit Transfer", "Edit Transfer"},
		{"Cambiar divisas", "Exchange Currencies"},
		{"Editar cambio de divisas", "Edit Currency Exchange"},
		{"Registrar devolución", "Record Refund"},
		{"Corregir devolución", "Correct Refund"},
		{"Ahorro", "Savings"},
		{"Política de ahorro", "Savings Policy"},
		{"Sincronizar ahorro", "Sync Savings"},
		{"Ahorro de un ingreso", "Income Savings"},
		{"Fondo de ahorro", "Savings Fund"},
		{"Metas de ahorro", "Savings Goals"},
		{"Reconciliación", "Reconciliation"},
		{"Configuración", "Settings"},
		{"Datos y respaldos", "Data & Backups"},
		{"Data & Backups", "Data & Backups"},
		{"Tasas de cambio", "Exchange Rates"},
		{"Cinta de indicadores", "Ticker Tape"},
		{"Ticker Tape", "Ticker Tape"},
		{"Inicio", "Home"},
		{"Movimientos", "Transactions"},
		{"Nueva Operación", "New Operation"},
	}
	for _, p := range pairs {
		if title == p.es || title == p.en {
			if lang == LangEN {
				return p.en
			}
			return p.es
		}
	}
	prefixes := []struct{ es, en string }{
		{"Condiciones de ", "Terms for "},
		{"Ajuste por indexación · ", "Indexation adjustment · "},
		{"Corregir ajuste · ", "Edit adjustment · "},
		{"Límite e histórico · ", "Limit & history · "},
		{"Corregir límite · ", "Edit limit · "},
		{"Pagar ", "Pay "},
		{"Estados de cuenta de ", "Statements for "},
		{"Compra con ", "Purchase on "},
		{"Cargo en ", "Charge on "},
		{"Corregir cargo de ", "Edit charge on "},
	}
	for _, p := range prefixes {
		if strings.HasPrefix(title, p.es) {
			if lang == LangEN {
				return p.en + strings.TrimPrefix(title, p.es)
			}
			return title
		}
		if strings.HasPrefix(title, p.en) {
			if lang == LangES {
				return p.es + strings.TrimPrefix(title, p.en)
			}
			return title
		}
	}
	return title
}
