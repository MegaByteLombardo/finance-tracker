package web

import (
	"bytes"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Renderer parses and executes html/templates.
type Renderer struct {
	fs      fs.FS
	funcMap template.FuncMap
}

// NewRenderer creates a new template renderer backed by an fs.FS.
func NewRenderer(templateFS fs.FS) *Renderer {
	r := &Renderer{
		fs: templateFS,
	}

	r.funcMap = template.FuncMap{
		"formatDate": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Format("2006-01-02")
		},
		"formatDisplayDate": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Format("Jan 02, 2006")
		},
		// Payment method names come from the database now, so there is nothing
		// to map: this only turns "no method" -- an opening balance -- into
		// something readable.
		"paymentMethodLabel": func(name *string) string {
			if name == nil || *name == "" {
				return "-"
			}
			return *name
		},
		"isBank": func(t AccountType) bool {
			return t == AccountTypeBank
		},
		"chargeKindLabel": ChargeKindLabel,
		// M8.2: a refund policy's name, and an optional date (a due date that
		// may be unknown) once a template has checked it is there.
		"refundPolicyLabel": RefundPolicyLabel,
		"derefTime": func(t *time.Time) time.Time {
			if t == nil {
				return time.Time{}
			}
			return *t
		},
		"derefInt": func(p *int) int {
			if p == nil {
				return 0
			}
			return *p
		},
		// accountTypeLabel names an account type for a screen.
		"accountTypeLabel": func(t any) string {
			switch fmt.Sprintf("%v", t) {
			case string(AccountTypeBank):
				return "Banco"
			case string(AccountTypeCash):
				return "Efectivo"
			case string(AccountTypeWallet):
				return "Billetera"
			case string(AccountTypeOther):
				return "Otra"
			case string(AccountTypeCreditCard):
				return "Tarjeta de crédito"
			default:
				return fmt.Sprintf("%v", t)
			}
		},
		"derefString": func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		},
		"derefSubtype": func(s *AccountSubtype) string {
			if s == nil {
				return ""
			}
			return string(*s)
		},
		"isNegative": func(n int64) bool {
			return n < 0
		},
		"formatAmount": func(val any) string {
			switch v := val.(type) {
			case string:
				return formatAmountString(v)
			case int64:
				return formatAmountString(strconv.FormatInt(v, 10))
			case int:
				return formatAmountString(strconv.Itoa(v))
			default:
				return formatAmountString(fmt.Sprintf("%v", val))
			}
		},
		"formatSignedAmount": func(tx TransactionView) string {
			if tx.Type == TransactionTypeTransfer && tx.Transfer != nil {
				return formatAmountString(tx.Transfer.AmountFormatted)
			}
			// An exchange has TWO amounts in two currencies and no single
			// figure that could stand for it. Asking for one here yields the
			// side the money left, signed and with its own code, and a caller
			// that wants both must read .Exchange.
			if tx.Type == TransactionTypeFXExchange && tx.Exchange != nil {
				return "-" + formatAmountString(tx.Exchange.SourceAmountFormatted)
			}
			amt := formatAmountString(tx.AmountFormatted)
			if (tx.Type == TransactionTypeIncome || tx.Type == TransactionTypeRefund || (tx.Type == TransactionTypeIndexAdjustment && tx.AmountMinor > 0)) && !strings.HasPrefix(amt, "+") {
				return "+" + amt
			}
			return amt
		},
		// exchangeLabel names an exchange the way a person would: by which
		// currency was bought.
		//
		// It is PRESENTATION ONLY. The ledger stores one type, FX_EXCHANGE, and
		// there is no BUY_USD or SELL_USD anywhere below this line; which
		// currency was bought is simply which one was the destination.
		"exchangeLabel": func(d *ExchangeDetail) string {
			if d == nil {
				return "Currency exchange"
			}
			switch {
			case d.IsPurchaseOf("USD"):
				return "Bought USD"
			case d.IsSaleOf("USD"):
				return "Sold USD"
			default:
				return d.SourceCurrencyCode + " → " + d.DestinationCurrencyCode
			}
		},
		// executionRateLabel renders "1 USD = 842.2067 VES", with a "≈" when the
		// rate has no finite decimal expansion.
		//
		// The orientation is the backend's. A template must never swap the two
		// codes to show the other direction: the inverse is a different number,
		// not the same string relabelled.
		"executionRateLabel": func(rate ExecutionRate) string {
			if rate.RateFormatted == "" {
				return ""
			}
			approximately := ""
			if !rate.Exact {
				approximately = "≈ "
			}
			return "1 " + rate.BaseCurrencyCode + " = " + approximately +
				formatAmountString(rate.RateFormatted) + " " + rate.QuoteCurrencyCode
		},
		// signedChange and signedRatio put a sign in front of a figure the
		// backend already computed and formatted. They are formatting, not
		// arithmetic: the "+" is the only thing they add.
		"signedChange": func(c Change) string {
			if !c.Defined {
				return "—"
			}
			prefix := ""
			if c.IsPositive() {
				prefix = "+"
			}
			return prefix + formatAmountString(c.AmountFormatted)
		},
		"signedRatio": func(r Ratio) string {
			if !r.Defined {
				return "—"
			}
			prefix := ""
			if r.IsPositive() {
				prefix = "+"
			}
			return prefix + r.Formatted + "%"
		},
		"ratio": func(r Ratio) string {
			if !r.Defined {
				return "—"
			}
			return r.Formatted + "%"
		},
		"spanishDate":      shortSpanishDate,
		"limitReasonLabel": LimitReasonLabel,
		"lower":            strings.ToLower,
		"upper":            strings.ToUpper,
		"seq": func(a, b any) bool {
			return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
		},
		"formatDateTime": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Format("2006-01-02 15:04:05 UTC")
		},
		"formatBytes": func(b int64) string {
			const unit = 1024
			if b < unit {
				return fmt.Sprintf("%d B", b)
			}
			div, exp := int64(unit), 0
			for n := b / unit; n >= unit; n /= unit {
				div *= unit
				exp++
			}
			return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
		},
	}

	return r
}

// IsHXRequest checks if the incoming request has the HX-Request header
func IsHXRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// funcsForRequest clones the shared FuncMap and binds request-scoped i18n
// functions so concurrent requests never share or mutate state.
func (rn *Renderer) funcsForRequest(r *http.Request) template.FuncMap {
	fm := maps.Clone(rn.funcMap)
	lang := LangFromRequest(r)
	currentURL := "/"
	if r != nil && r.URL != nil {
		currentURL = safeReturn(r.URL.Path, "/")
	}

	fm["lang"] = func() string { return string(lang) }
	fm["isES"] = func() bool { return lang == LangES }
	fm["isEN"] = func() bool { return lang == LangEN }
	fm["otherLang"] = func() string {
		if lang == LangES {
			return string(LangEN)
		}
		return string(LangES)
	}
	fm["returnToURL"] = func() string { return currentURL }
	fm["t"] = func(key string) string { return T(lang, key) }
	fm["tf"] = func(key string, args ...any) string { return Tf(lang, key, args...) }
	fm["shortDate"] = func(t time.Time) string { return shortDate(lang, t) }
	fm["spanishDate"] = func(t time.Time) string { return shortDate(lang, t) }
	fm["joinDates"] = func(dates []time.Time) string {
		parts := make([]string, 0, len(dates))
		for _, d := range dates {
			parts = append(parts, d.Format("2006-01-02"))
		}
		return strings.Join(parts, ", ")
	}
	fm["formatDisplayDate"] = func(t time.Time) string { return displayDate(lang, t) }
	fm["accountTypeLabel"] = func(t any) string { return accountTypeLabelLang(lang, t) }
	fm["accountSubtypeLabel"] = func(s any) string { return accountSubtypeLabelLang(lang, s) }
	fm["chargeKindLabel"] = func(k string) string { return chargeKindLabelLang(lang, k) }
	fm["refundPolicyLabel"] = func(p string) string { return refundPolicyLabelLang(lang, p) }
	fm["limitReasonLabel"] = func(reason string) string { return limitReasonLabelLang(lang, reason) }
	fm["denominationLabel"] = func(d string) string { return denominationLabelLang(lang, d) }
	fm["cardCycleStatusLabel"] = func(s string) string { return cardCycleStatusLabelLang(lang, s) }
	fm["cardAllocationLabel"] = func(target string) string { return cardAllocationLabelLang(lang, target) }
	fm["cardMovementLabel"] = func(kind, fallback string) string { return cardMovementLabelLang(lang, kind, fallback) }
	fm["cardRoleLabel"] = func(role, fallback string) string { return cardRoleLabelLang(lang, role, fallback) }
	fm["cardWarningText"] = func(w CardWarningView) string { return cardWarningTextLang(lang, w) }
	fm["rateSourceLabel"] = func(s RateSource) string { return rateSourceLabelLang(lang, s) }
	fm["rateMethodLabel"] = func(m RateMethod) string { return rateMethodLabelLang(lang, m) }
	fm["exchangeLabel"] = func(d *ExchangeDetail) string { return exchangeLabelLang(lang, d) }
	fm["presetLabel"] = func(p DashboardPreset) string { return presetLabelLang(lang, p) }
	fm["presetDesc"] = func(p DashboardPreset) string { return presetDescLang(lang, p) }
	fm["changeUnavailable"] = func(c Change) string { return changeUnavailableLang(lang, c) }
	fm["spendingUnavailable"] = func(s Spending) string { return spendingChangeUnavailableLang(lang, s) }
	fm["recapGranularityLabel"] = func(g RecapGranularity) string { return recapGranularityLabelLang(lang, g) }
	fm["recapNoun"] = func(g RecapGranularity) string { return recapGranularityNounLang(lang, g) }
	fm["recapTitle"] = func(rec Recap) string { return recapTitleLang(lang, rec) }
	fm["indicatorLabel"] = func(i Indicator) string { return recapIndicatorLabelLang(lang, i) }
	fm["indicatorRule"] = func(i Indicator) string { return recapIndicatorRuleLang(lang, i) }
	fm["indicatorVerdict"] = func(i Indicator) string { return recapIndicatorVerdictLang(lang, i) }
	fm["recapHelp"] = func(rec Recap, key string) RecapHelp { return recapHelpLang(lang, rec, key) }
	fm["recapIndicatorHelp"] = func(rec Recap, i Indicator) RecapHelp { return recapIndicatorHelpLang(lang, rec, i) }
	fm["savingsStatusLabel"] = func(status, confirm, fallback string) string {
		return savingsStatusLabelLang(lang, status, confirm, fallback)
	}
	fm["savingsSyncActionLabel"] = func(action, fallback string) string {
		return savingsSyncActionLabelLang(lang, action, fallback)
	}
	fm["savingsGoalStatusLabel"] = func(status, fallback string) string {
		return savingsGoalStatusLabelLang(lang, status, fallback)
	}
	fm["savingsPendingLabel"] = func(s SavingsSuggestion) string {
		return savingsPendingLabelLang(lang, s)
	}
	fm["savingsHelp"] = func(key string) RecapHelp {
		return savingsHelpLang(lang, key)
	}
	return fm
}

// RenderPage renders a full HTML page with the base layout.
func (rn *Renderer) RenderPage(w http.ResponseWriter, r *http.Request, status int, pageTemplate string, data PageData) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	if data.Lang == "" {
		data.Lang = LangFromRequest(r)
	}
	data.Title = localizePageTitle(data.Lang, data.Title)
	if data.CurrentURL == "" && r != nil && r.URL != nil {
		data.CurrentURL = safeReturn(r.URL.Path, "/")
	}

	cleanPage := filepath.ToSlash(pageTemplate)
	cleanPage = strings.TrimPrefix(cleanPage, "/")

	tmpl, err := template.New("base.html").Funcs(rn.funcsForRequest(r)).ParseFS(
		rn.fs,
		"layouts/base.html",
		"components/nav.html",
		"components/alerts.html",
		"components/empty_state.html",
		"components/net_worth_chart.html",
		"components/category_history_chart.html",
		"components/help.html",
		"components/card_terms_fields.html",
		"components/card_obligations.html",
		"components/ticker_bay.html",
		"components/category_drilldown.html",
		cleanPage,
	)
	if err != nil {
		http.Error(w, fmt.Sprintf("Template parse error: %v", err), http.StatusInternalServerError)
		return err
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "base.html", data); err != nil {
		http.Error(w, fmt.Sprintf("Template execute error: %v", err), http.StatusInternalServerError)
		return err
	}

	w.WriteHeader(status)
	_, err = io.Copy(w, &buf)
	return err
}

// RenderMobilePage renders a mobile HTML page with mobile layouts and components.
func (rn *Renderer) RenderMobilePage(w http.ResponseWriter, r *http.Request, status int, pageTemplate string, data any) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	if pd, ok := data.(PageData); ok {
		if pd.Lang == "" {
			pd.Lang = LangFromRequest(r)
		}
		pd.Title = localizePageTitle(pd.Lang, pd.Title)
		if pd.CurrentURL == "" && r != nil && r.URL != nil {
			pd.CurrentURL = safeReturn(r.URL.Path, "/")
		}
		data = pd
	}

	cleanPage := filepath.ToSlash(pageTemplate)
	cleanPage = strings.TrimPrefix(cleanPage, "/")

	tmpl, err := template.New("mobile_base.html").Funcs(rn.funcsForRequest(r)).ParseFS(
		rn.fs,
		"layouts/mobile_base.html",
		"components/mobile/mobile_header.html",
		"components/mobile/net_worth_summary.html",
		"components/mobile/currency_balances.html",
		"components/net_worth_chart.html",
		"components/category_history_chart.html",
		"components/mobile/net_worth_history.html",
		"components/mobile/cash_flow_summary.html",
		"components/mobile/recent_transactions.html",
		"components/mobile/transaction_item.html",
		"components/mobile/floating_action_button.html",
		"components/mobile/new_operation_sheet.html",
		"components/mobile/bottom_navigation.html",
		"components/mobile/transactions_header.html",
		"components/mobile/transactions_search_filter.html",
		"components/mobile/transactions_summary.html",
		"components/mobile/transactions_group.html",
		"components/mobile/accounts_header.html",
		"components/mobile/account_card.html",
		"components/mobile/accounts_currency_group.html",
		"components/mobile/operation_form.html",
		"components/mobile/categories_view.html",
		"components/mobile/payment_methods_view.html",
		"components/help.html",
		"components/ticker_bay.html",
		"components/category_drilldown.html",
		cleanPage,
	)
	if err != nil {
		http.Error(w, fmt.Sprintf("Mobile template parse error: %v", err), http.StatusInternalServerError)
		return err
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "mobile_base.html", data); err != nil {
		http.Error(w, fmt.Sprintf("Mobile template execute error: %v", err), http.StatusInternalServerError)
		return err
	}

	w.WriteHeader(status)
	_, err = io.Copy(w, &buf)
	return err
}

// RenderPartial renders only a partial template fragment without the full layout.
func (rn *Renderer) RenderPartial(w http.ResponseWriter, r *http.Request, status int, partialTemplate string, templateName string, data any) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	cleanPartial := filepath.ToSlash(partialTemplate)
	cleanPartial = strings.TrimPrefix(cleanPartial, "/")

	content, err := fs.ReadFile(rn.fs, cleanPartial)
	if err != nil {
		http.Error(w, fmt.Sprintf("Partial read error: %v", err), http.StatusInternalServerError)
		return err
	}

	tmpl, err := template.New(templateName).Funcs(rn.funcsForRequest(r)).Parse(string(content))
	if err != nil {
		http.Error(w, fmt.Sprintf("Partial parse error: %v", err), http.StatusInternalServerError)
		return err
	}

	var buf bytes.Buffer
	if t := tmpl.Lookup(templateName); t != nil {
		err = tmpl.ExecuteTemplate(&buf, templateName, data)
	} else {
		err = tmpl.Execute(&buf, data)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("Partial execute error: %v", err), http.StatusInternalServerError)
		return err
	}

	w.WriteHeader(status)
	_, err = io.Copy(w, &buf)
	return err
}

// formatAmountString formats a decimal amount with thousands separators, preserving decimal places.
// E.g. "1234567.89" -> "1,234,567.89", "-25.00" -> "-25.00", "0.00" -> "0.00".
func formatAmountString(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	sign := ""
	if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		sign = "+"
		s = s[1:]
	}

	intPart, fracPart, hasPoint := strings.Cut(s, ".")

	var buf strings.Builder
	n := len(intPart)
	for i, ch := range intPart {
		if i > 0 && (n-i)%3 == 0 {
			buf.WriteByte(',')
		}
		buf.WriteRune(ch)
	}

	if hasPoint {
		return sign + buf.String() + "." + fracPart
	}
	return sign + buf.String()
}
