package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MobileTransactionsPageView holds all data needed to render the mobile transactions feed.
type MobileTransactionsPageView struct {
	Header     MobileTransactionsHeaderView
	Summary    TransactionsSummaryView
	DateGroups []TransactionDateGroup
	Navigation MobileNavView
}

// MobileTransactionsHeaderView holds metadata for the transactions top bar.
type MobileTransactionsHeaderView struct {
	TotalCount         int
	CurrentPeriodLabel string
}

// TransactionsSummaryView is the month's income and expenses, as
// internal/analytics computed them: from the first of the month to today,
// INCOME and EXPENSE only, each at the rate of its own day, in the valuation
// base. The handler copies it; it adds nothing up.
type TransactionsSummaryView struct {
	Available bool

	IncomeFormatted  string
	ExpenseFormatted string
	CurrencyCode     string

	// Complete is false when some flow had no rate on its day. MissingMessage
	// then names the currencies left out of the totals.
	Complete       bool
	MissingMessage string

	// ErrorMessage replaces the figures when they could not be computed.
	ErrorMessage string
}

// TransactionDateGroup groups transactions by chronological date headings.
type TransactionDateGroup struct {
	DateHeading   string
	GroupSubtotal string
	Items         []MobileTransactionItem
}

// mapMobileTransactionItem turns a domain TransactionView into a presentation MobileTransactionItem.
func mapMobileTransactionItem(tx TransactionView) MobileTransactionItem {
	return mapMobileTransactionItemLang(tx, DefaultLang)
}

func mapMobileTransactionItemLang(tx TransactionView, lang Lang) MobileTransactionItem {
	idStr := strconv.FormatInt(tx.ID, 10)
	dateLabel := fmt.Sprintf("%02d %s", tx.EffectiveDate.Day(), monthShort(lang, tx.EffectiveDate.Month()))
	if lang == LangEN {
		dateLabel = fmt.Sprintf("%s %02d", monthShort(lang, tx.EffectiveDate.Month()), tx.EffectiveDate.Day())
	}

	if tx.Type == TransactionTypeTransfer && tx.Transfer != nil {
		merchant := "Transferencia interna"
		catName := "Transferencia"
		if lang == LangEN {
			merchant = "Internal transfer"
			catName = "Transfer"
		}
		if tx.Description != nil && *tx.Description != "" {
			merchant = *tx.Description
		}
		accountName := tx.Transfer.SourceAccountName + " → " + tx.Transfer.DestinationAccountName
		return MobileTransactionItem{
			ID:              idStr,
			Merchant:        merchant,
			AccountName:     accountName,
			CategoryName:    catName,
			DateLabel:       dateLabel,
			AmountFormatted: formatAmountString(tx.Transfer.AmountFormatted) + " " + tx.CurrencyCode,
			Type:            "TRANSFER",
			CategoryIcon:    "transfer",
			IsPositive:      false,
			CurrencyCode:    tx.CurrencyCode,
		}
	}

	if tx.Type == TransactionTypeFXExchange && tx.Exchange != nil {
		detail := tx.Exchange

		merchant := exchangeHeadlineLang(detail, lang)
		catName := "Cambio de divisas"
		if lang == LangEN {
			catName = "Currency exchange"
		}
		if tx.Description != nil && *tx.Description != "" {
			merchant = *tx.Description
		}

		return MobileTransactionItem{
			ID:              idStr,
			Merchant:        merchant,
			AccountName:     detail.SourceAccountName + " → " + detail.DestinationAccountName,
			CategoryName:    catName,
			DateLabel:       dateLabel,
			AmountFormatted: "- " + formatAmountString(detail.SourceAmountFormatted) + " " + detail.SourceCurrencyCode,
			SecondaryAmountFormatted: "+ " + formatAmountString(detail.DestinationAmountFormatted) +
				" " + detail.DestinationCurrencyCode,
			RateLabel:    exchangeRateLabel(detail.ExecutionRate),
			Type:         "FX_EXCHANGE",
			CategoryIcon: "exchange",
			IsPositive:   false,
			CurrencyCode: detail.SourceCurrencyCode,
		}
	}

	if tx.Type == TransactionTypeIncome {
		merchant := T(lang, "common.income")
		if tx.Description != nil && *tx.Description != "" {
			merchant = *tx.Description
		} else if tx.CategoryName != nil {
			merchant = *tx.CategoryName
		}
		catName := T(lang, "common.income")
		if tx.CategoryName != nil {
			catName = *tx.CategoryName
		}
		catIcon, _ := inferCategoryIconAndEmoji(catName)
		amtStr := "+" + strings.TrimPrefix(formatAmountString(tx.AmountFormatted), "+") + " " + tx.CurrencyCode
		return MobileTransactionItem{
			ID:              idStr,
			Merchant:        merchant,
			AccountName:     tx.AccountName,
			CategoryName:    catName,
			DateLabel:       dateLabel,
			AmountFormatted: amtStr,
			Type:            "INCOME",
			CategoryIcon:    catIcon,
			IsPositive:      true,
			CurrencyCode:    tx.CurrencyCode,
		}
	}

	if tx.Type == TransactionTypeExpense {
		merchant := T(lang, "common.expense")
		if tx.Description != nil && *tx.Description != "" {
			merchant = *tx.Description
		} else if tx.CategoryName != nil {
			merchant = *tx.CategoryName
		}
		catName := T(lang, "common.expense")
		if tx.CategoryName != nil {
			catName = *tx.CategoryName
		}
		catIcon, _ := inferCategoryIconAndEmoji(catName)
		amtStr := "-" + strings.TrimPrefix(formatAmountString(tx.AmountFormatted), "-") + " " + tx.CurrencyCode
		return MobileTransactionItem{
			ID:              idStr,
			Merchant:        merchant,
			AccountName:     tx.AccountName,
			CategoryName:    catName,
			DateLabel:       dateLabel,
			AmountFormatted: amtStr,
			Type:            "EXPENSE",
			CategoryIcon:    catIcon,
			IsPositive:      false,
			CurrencyCode:    tx.CurrencyCode,
		}
	}

	// OPENING_BALANCE
	openingMerchant := "Saldo inicial"
	openingCat := "Apertura"
	if lang == LangEN {
		openingMerchant = "Opening balance"
		openingCat = "Opening"
	}
	return MobileTransactionItem{
		ID:              idStr,
		Merchant:        openingMerchant,
		AccountName:     tx.AccountName,
		CategoryName:    openingCat,
		DateLabel:       dateLabel,
		AmountFormatted: formatAmountString(tx.AmountFormatted) + " " + tx.CurrencyCode,
		Type:            "OPENING_BALANCE",
		CategoryIcon:    "briefcase",
		IsPositive:      true,
		CurrencyCode:    tx.CurrencyCode,
	}
}

// handleMobileTransactions serves the mobile transactions view populated with real database movements.
func handleMobileTransactions(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		txs, err := svcs.Ledger.ListTransactions(ctx, ListTransactionsInput{Limit: 100})
		if err != nil {
			logger.Error("listing transactions for mobile view", slog.Any("error", err))
			http.Error(w, "Failed to load transactions", http.StatusInternalServerError)
			return
		}

		lang := LangFromRequest(r)
		now := time.Now().In(economicLocation)
		mName := monthName(lang, now.Month())
		if len(mName) > 0 {
			mName = strings.ToUpper(mName[:1]) + mName[1:]
		}
		currentPeriod := fmt.Sprintf("%s %d", mName, now.Year())

		// Group by date heading
		var dateGroupHeadings []string
		itemsByHeading := make(map[string][]MobileTransactionItem)

		for _, tx := range txs {
			heading := formatDateHeading(lang, tx.EffectiveDate)
			if _, exists := itemsByHeading[heading]; !exists {
				dateGroupHeadings = append(dateGroupHeadings, heading)
			}
			mItem := mapMobileTransactionItemLang(tx, lang)
			itemsByHeading[heading] = append(itemsByHeading[heading], mItem)
		}

		var dateGroups []TransactionDateGroup
		for _, h := range dateGroupHeadings {
			dateGroups = append(dateGroups, TransactionDateGroup{
				DateHeading: h,
				Items:       itemsByHeading[h],
			})
		}

		// The month's totals come from the analytics service, by the same rules
		// as the dashboard. They used to be summed here, over whichever hundred
		// rows the list happened to show -- future-dated ones included -- under
		// a heading that named the month. A failure is a message, not a 500:
		// the list below needs no exchange rate.
		summary := TransactionsSummaryView{}
		if cf, cerr := svcs.Analytics.MonthToDateCashFlow(ctx); cerr != nil {
			logger.Error("computing the month's cash flow", slog.Any("error", cerr))
			if lang == LangEN {
				summary.ErrorMessage = "Could not calculate the month's cash flow."
			} else {
				summary.ErrorMessage = "No se pudo calcular el flujo del mes."
			}
		} else {
			summary = toTransactionsSummaryLang(cf, lang)
		}

		data := MobileTransactionsPageView{
			Header: MobileTransactionsHeaderView{
				TotalCount:         len(txs),
				CurrentPeriodLabel: currentPeriod,
			},
			Summary:    summary,
			DateGroups: dateGroups,
			Navigation: MobileNavView{
				ActiveTab: "movimientos",
			},
		}

		pageData := PageData{
			Title: "Movimientos",
			Data:  data,
		}

		if err := renderer.RenderMobilePage(w, r, http.StatusOK, "mobile/transactions.html", pageData); err != nil {
			logger.Error("rendering mobile transactions", slog.Any("error", err))
		}
	}
}

// DefaultMobileTransactionsMockData returns rich UI mock data for the Movimientos view.
func DefaultMobileTransactionsMockData() MobileTransactionsPageView {
	return MobileTransactionsPageView{
		Header: MobileTransactionsHeaderView{
			TotalCount:         9,
			CurrentPeriodLabel: "Septiembre 2026",
		},
		Summary: TransactionsSummaryView{
			Available: true, IncomeFormatted: "1170.00", ExpenseFormatted: "41.99",
			CurrencyCode: "USD", Complete: true,
		},
		DateGroups: []TransactionDateGroup{
			{
				DateHeading:   "Hoy, 6 de septiembre",
				GroupSubtotal: "- Bs 1,240.00 · - $18.50",
				Items: []MobileTransactionItem{
					{
						ID:              "tx-m1",
						Merchant:        "Supermercado Automercados Plaza's",
						AccountName:     "Banesco",
						CategoryName:    "Alimentación",
						DateLabel:       "14:32",
						AmountFormatted: "- Bs 1,240.00",
						Type:            "EXPENSE",
						CategoryIcon:    "cart",
						IsPositive:      false,
						CurrencyCode:    "VES",
					},
					{
						ID:              "tx-m2",
						Merchant:        "Café & Panadería",
						AccountName:     "Efectivo USD",
						CategoryName:    "Comida & Café",
						DateLabel:       "09:15",
						AmountFormatted: "- $18.50",
						Type:            "EXPENSE",
						CategoryIcon:    "coffee",
						IsPositive:      false,
						CurrencyCode:    "USD",
					},
				},
			},
		},
		Navigation: MobileNavView{
			ActiveTab: "movimientos",
		},
	}
}

// toTransactionsSummary carries the month's cash flow into the summary card.
func toTransactionsSummary(cf CashFlow) TransactionsSummaryView {
	return toTransactionsSummaryLang(cf, DefaultLang)
}

func toTransactionsSummaryLang(cf CashFlow, lang Lang) TransactionsSummaryView {
	view := TransactionsSummaryView{
		Available:        true,
		IncomeFormatted:  cf.IncomeFormatted,
		ExpenseFormatted: cf.ExpenseFormatted,
		CurrencyCode:     cf.CurrencyCode,
		Complete:         cf.Complete,
	}
	if !cf.Complete {
		codes := make([]string, 0, len(cf.Missing))
		for _, m := range cf.Missing {
			codes = append(codes, m.CurrencyCode)
		}
		if lang == LangEN {
			view.MissingMessage = "Missing rate to value movements in " + strings.Join(codes, ", ") +
				"; they are excluded from these totals."
		} else {
			view.MissingMessage = "Sin tasa para valorar movimientos en " + strings.Join(codes, ", ") +
				"; no están incluidos en estos totales."
		}
	}
	return view
}

func exchangeHeadline(d *ExchangeDetail) string {
	return exchangeHeadlineLang(d, DefaultLang)
}

func exchangeHeadlineLang(d *ExchangeDetail, lang Lang) string {
	if lang == LangEN {
		switch {
		case d.IsPurchaseOf("USD"):
			return "Bought USD"
		case d.IsSaleOf("USD"):
			return "Sold USD"
		default:
			return "Exchange " + d.SourceCurrencyCode + " → " + d.DestinationCurrencyCode
		}
	}
	switch {
	case d.IsPurchaseOf("USD"):
		return "Compra de USD"
	case d.IsSaleOf("USD"):
		return "Venta de USD"
	default:
		return "Cambio " + d.SourceCurrencyCode + " → " + d.DestinationCurrencyCode
	}
}

// exchangeRateLabel renders the derived execution rate: "1 USD = 842.2067 VES",
// prefixed with "≈" when the rate has no finite decimal expansion.
//
// The orientation is the backend's and must not be reversed here: the inverse of
// a rate is a different number, not the same string with the codes swapped.
func exchangeRateLabel(rate ExecutionRate) string {
	if rate.RateFormatted == "" {
		return ""
	}
	approximately := ""
	if !rate.Exact {
		approximately = "≈ "
	}
	return "1 " + rate.BaseCurrencyCode + " = " + approximately +
		formatAmountString(rate.RateFormatted) + " " + rate.QuoteCurrencyCode
}
