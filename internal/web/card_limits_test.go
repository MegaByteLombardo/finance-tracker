package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIndexAdjustmentRoutes(t *testing.T) {
	t.Parallel()

	fs, router := cardsServer(t)
	fs.Cards.Cards[9] = CreditCardView{
		AccountID: 9, Name: "Plaza UVC", CurrencyCode: "VES", MinorUnit: 2, IsActive: true,
		StatementDay: 25, Denomination: "INDEXED", DenominationConfirmed: true,
		HasLimit: true, CreditLimitFormatted: "170000.00",
		BalanceMinor: -17000000, BalanceFormatted: "-170000.00",
		DebtMinor: 17000000, DebtFormatted: "170000.00",
	}
	fs.mu.Lock()
	fs.accounts[9] = Account{ID: 9, Name: "Plaza UVC", Type: AccountTypeCreditCard, CurrencyCode: "VES", IsActive: true}
	fs.transactions = append(fs.transactions, TransactionView{
		ID: 555, Type: TransactionTypeIndexAdjustment, AccountID: 9, AccountName: "Plaza UVC",
		CurrencyCode: "VES", MinorUnit: 2, AmountMinor: -1000000, AmountFormatted: "-10000.00",
		EffectiveDate: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
	})
	fs.mu.Unlock()

	// Card detail shows the indexation button for INDEXED only.
	res, body := do(t, router, http.MethodGet, "/cards/9", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "/cards/9/index-adjustment") {
		t.Errorf("GET /cards/9 = %d, missing index adjustment button", res.StatusCode)
	}
	res, body = do(t, router, http.MethodGet, "/cards/7", nil)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "/cards/7/index-adjustment") {
		t.Errorf("GET /cards/7 = %d, nominal card should not show index adjustment action", res.StatusCode)
	}

	// Submitting on a NOMINAL card returns 422.
	res, body = do(t, router, http.MethodPost, "/cards/7/index-adjustment", url.Values{
		"request_key": {"0123456789abcdef0123"}, "effective_date": {"2026-11-01"}, "new_limit": {"1500.00"},
	})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Indexada") {
		t.Errorf("POST nominal index adjustment = %d, want 422", res.StatusCode)
	}

	// Empty limit and debt returns 422 preserving request_key.
	res, body = do(t, router, http.MethodPost, "/cards/9/index-adjustment", url.Values{
		"request_key": {"0123456789abcdef0124"}, "effective_date": {"2026-11-01"},
	})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `value="0123456789abcdef0124"`) {
		t.Errorf("POST empty index adjustment = %d, want 422 keeping request_key", res.StatusCode)
	}

	// Valid submission redirects 303 to /cards/9.
	res, _ = do(t, router, http.MethodPost, "/cards/9/index-adjustment", url.Values{
		"request_key": {"0123456789abcdef0125"}, "effective_date": {"2026-11-01"},
		"new_limit": {"180000.00"}, "debt_mode": {"NEW_DEBT"}, "debt_amount": {"180000.00"},
	})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/cards/9" {
		t.Errorf("POST valid index adjustment = %d (%q), want 303 -> /cards/9", res.StatusCode, res.Header.Get("Location"))
	}
	if len(fs.Cards.IndexAdjustments) != 1 {
		t.Errorf("recorded index adjustments = %d, want 1", len(fs.Cards.IndexAdjustments))
	}

	// Generic /transactions/555/edit redirects to the card's index-adjustment edit form.
	res, _ = do(t, router, http.MethodGet, "/transactions/555/edit?return_to=/cards/9", nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/cards/9/index-adjustments/555/edit?return_to=/cards/9" {
		t.Errorf("GET /transactions/555/edit = %d (%q)", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ := do(t, router, http.MethodPost, "/transactions/555", url.Values{"amount": {"100.00"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /transactions/555 = %d, want 400", res.StatusCode)
	}

	// Edit form GET & POST.
	res, body = do(t, router, http.MethodGet, "/cards/9/index-adjustments/555/edit?return_to=/cards/9", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "-10000.00") {
		t.Errorf("GET edit index adjustment = %d", res.StatusCode)
	}
	res, _ = do(t, router, http.MethodPost, "/cards/9/index-adjustments/555", url.Values{
		"return_to": {"/cards/9"}, "amount": {"-12000.00"}, "effective_date": {"2026-11-02"},
	})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/cards/9" {
		t.Errorf("POST edit index adjustment = %d (%q)", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestCardLimitsRoutes(t *testing.T) {
	t.Parallel()

	fs, router := cardsServer(t)
	fs.Cards.LimitEvaluations[7] = CardLimitEvaluationView{
		HasHistory:             true,
		BaseCurrencyCode:       "USD",
		InitialLimitFormatted:  "1000.00",
		CurrentLimitFormatted:  "2000.00",
		RealNetGrowthFormatted: "1000.00",
		RealNetGrowthPositive:  true,
		RealIncreaseCount:      1,
	}
	fs.Cards.LimitEvents[42] = CardLimitEventView{
		ID: 42, EffectiveDate: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		LimitFormatted: "2000.00", Reason: "INCREASE", ReasonLabel: "Aumento de límite", IsReal: true,
	}

	res, body := do(t, router, http.MethodGet, "/cards/7/limits", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "2,000.00") || !strings.Contains(body, "Crecimiento real acumulado") {
		t.Errorf("GET /cards/7/limits = %d", res.StatusCode)
	}

	// Missing limit returns 422.
	res, _ = do(t, router, http.MethodPost, "/cards/7/limits", url.Values{
		"effective_date": {"2026-11-01"}, "limit": {""}, "reason": {"INCREASE"},
	})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("POST blank limit = %d, want 422", res.StatusCode)
	}

	// Valid record redirects 303.
	res, _ = do(t, router, http.MethodPost, "/cards/7/limits", url.Values{
		"effective_date": {"2026-11-01"}, "limit": {"3000.00"}, "reason": {"INCREASE"}, "notes": {"Buen historial"},
	})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/cards/7/limits" {
		t.Errorf("POST valid limit = %d (%q)", res.StatusCode, res.Header.Get("Location"))
	}
	if len(fs.Cards.LimitChanges) != 1 {
		t.Errorf("recorded limit changes = %d, want 1", len(fs.Cards.LimitChanges))
	}

	// Edit & Delete.
	res, body = do(t, router, http.MethodGet, "/cards/7/limits/42/edit", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "2000.00") {
		t.Errorf("GET /cards/7/limits/42/edit = %d", res.StatusCode)
	}
	res, _ = do(t, router, http.MethodPost, "/cards/7/limits/42", url.Values{
		"effective_date": {"2026-10-02"}, "limit": {"2500.00"}, "reason": {"INCREASE"},
	})
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("POST /cards/7/limits/42 = %d", res.StatusCode)
	}
	res, _ = do(t, router, http.MethodPost, "/cards/7/limits/42/delete", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("POST /cards/7/limits/42/delete = %d", res.StatusCode)
	}
	if res, _ := do(t, router, http.MethodGet, "/cards/7/limits/42/edit", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("GET deleted limit event = %d, want 404", res.StatusCode)
	}
}
