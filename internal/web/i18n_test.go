package web

import (
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var fmtVerbPattern = regexp.MustCompile(`%(?:\d+\$)?[+#\-0]*\d*(?:\.\d+)?[bcdeEfFgGosqxXvtTp%]`)

func fmtVerbs(s string) []string {
	raw := fmtVerbPattern.FindAllString(s, -1)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if v == "%%" {
			continue
		}
		out = append(out, v)
	}
	return out
}

func TestI18nCatalogParity(t *testing.T) {
	t.Parallel()

	for k, v := range esMessages {
		if strings.TrimSpace(v) == "" {
			t.Errorf("esMessages[%q] is empty", k)
		}
		enVal, ok := enMessages[k]
		if !ok {
			t.Errorf("key %q exists in esMessages but is missing from enMessages", k)
			continue
		}
		esVerbs := fmtVerbs(v)
		enVerbs := fmtVerbs(enVal)
		if strings.Join(esVerbs, ",") != strings.Join(enVerbs, ",") {
			t.Errorf("key %q format verb mismatch: es=%v (%q), en=%v (%q)", k, esVerbs, v, enVerbs, enVal)
		}
	}

	for k, v := range enMessages {
		if strings.TrimSpace(v) == "" {
			t.Errorf("enMessages[%q] is empty", k)
		}
		if _, ok := esMessages[k]; !ok {
			t.Errorf("key %q exists in enMessages but is missing from esMessages", k)
		}
	}
}

func TestAllTemplatesUseDefinedI18nKeys(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..", "web", "templates")
	// Match {{ ... t "key" ... }} and {{ ... tf "key" ... }} including nested parens like (t "key").
	keyPattern := regexp.MustCompile(`\b(?:t|tf)\s+"([a-zA-Z0-9_.\-]+)"`)

	var count int
	missing := map[string][]string{}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".html" {
			return nil
		}
		count++
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)

		for _, m := range keyPattern.FindAllStringSubmatch(string(data), -1) {
			key := m[1]
			_, inES := esMessages[key]
			_, inEN := enMessages[key]
			if !inES || !inEN {
				missing[key] = append(missing[key], rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking templates: %v", err)
	}
	if count != 97 {
		t.Logf("note: scanned %d HTML templates under %s", count, root)
	}
	if count == 0 {
		t.Fatalf("expected templates under %s", root)
	}

	keys := make([]string, 0, len(missing))
	for k := range missing {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Errorf("undefined i18n key %q used in: %s", k, strings.Join(missing[k], ", "))
	}
}

func TestLanguageSwitchEndpointsAndSafeRedirects(t *testing.T) {
	t.Parallel()

	fs := NewFakeServices()
	router := testRouter(t, fs)

	// GET /lang?lang=en&return_to=/settings
	rec := get(t, router, "/lang?lang=en&return_to=/settings")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("GET /lang status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/settings" {
		t.Errorf("Location = %q, want /settings", loc)
	}
	cookies := rec.Result().Cookies()
	var found *http.Cookie
	for _, c := range cookies {
		if c.Name == langCookieName {
			found = c
		}
	}
	if found == nil || found.Value != "en" || found.Path != "/" || found.MaxAge != langCookieMaxAge {
		t.Fatalf("ft_lang cookie = %+v, want value=en path=/ maxAge=%d", found, langCookieMaxAge)
	}

	// POST /settings/language strips stale ?lang= from return_to
	rec = post(t, router, "/settings/language", url.Values{
		"lang":      {"es"},
		"return_to": {"/recap?period=week&lang=en"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/language status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/recap?period=week" {
		t.Errorf("Location = %q, want /recap?period=week", loc)
	}

	// Hostile return_to values must never redirect off-origin
	for _, hostile := range []string{"//evil.example", `/\evil.example`, "https://evil.example"} {
		rec = get(t, router, "/lang?lang=en&return_to="+url.QueryEscape(hostile))
		if loc := rec.Header().Get("Location"); loc != "/" {
			t.Errorf("hostile return_to %q redirected to %q, want /", hostile, loc)
		}
	}

	// Same-origin Referer is respected when return_to is omitted
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/lang?lang=en", nil)
	req.Header.Set("Referer", "http://localhost:8080/accounts?lang=es")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/accounts" {
		t.Errorf("same-origin Referer redirected to %q, want /accounts", loc)
	}

	// Cross-origin Referer is ignored
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8080/lang?lang=en", nil)
	req.Header.Set("Referer", "https://evil.example/phish")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("cross-origin Referer redirected to %q, want /", loc)
	}
}

func getWithLang(t *testing.T, router http.Handler, path string, lang Lang) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: langCookieName, Value: string(lang)})
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestRoutesRenderInSpanishAndEnglish(t *testing.T) {
	t.Parallel()

	f := NewFakeServices()
	if err := f.SeedSampleData(t.Context()); err != nil {
		t.Fatalf("seeding sample data: %v", err)
	}
	d := sampleAnalytics()
	f.Analytics = &FakeAnalytics{}
	f.Analytics.Set(d)
	f.Analytics.SetRecap(tickerRecap())

	svcs := f.BuildServices()
	svcs.Savings = sampleSavings()
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), svcs, DefaultConfig())

	cases := []struct {
		path   string
		wantES string
		wantEN string
	}{
		{"/", "Panel", "Dashboard"},
		{"/mobile", "Hola, Andres", "Hello, Andres"},
		{"/recap", "Resumen", "Recap"},
		{"/mobile/recap", "Gasto diario", "Daily spend"},
		{"/accounts", "Cuentas", "Accounts"},
		{"/mobile/cuentas", "Distribución de saldos", "Balance breakdown"},
		{"/cards", "Tarjetas de crédito", "Credit Cards"},
		{"/transactions", "Transacciones", "Transactions"},
		{"/mobile/movimientos", "Movimientos", "Transactions"},
		{"/categories", "Categorías", "Categories"},
		{"/mobile/categorias", "Categorías", "Categories"},
		{"/payment-methods", "Métodos de pago", "Payment Methods"},
		{"/mobile/metodos-pago", "Métodos de pago", "Payment Methods"},
		{"/savings", "Ahorro", "Savings"},
		{"/mobile/ahorro", "Lo que tu política propone apartar", "What your policy proposes setting aside"},
		{"/settings", "Configuración", "Settings"},
		{"/mobile/configuracion", "Idioma", "Language"},
		{"/settings/exchange-rates", "Tasas de cambio", "Exchange Rates"},
		{"/mobile/tasas", "Tasas registradas", "Recorded rates"},
		{"/settings/data", "Datos y respaldos", "Data &amp; Backups"},
		{"/settings/ticker", "Volver a configuración", "Back to settings"},
		{"/ticker", "USD/día", "USD/day"},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			recES := getWithLang(t, router, tc.path, LangES)
			if recES.Code != http.StatusOK {
				t.Fatalf("ES GET %s status = %d", tc.path, recES.Code)
			}
			bodyES := recES.Body.String()
			if tc.path != "/ticker" && !strings.Contains(bodyES, `<html lang="es"`) {
				t.Errorf("ES GET %s missing <html lang=\"es\">", tc.path)
			}
			if !strings.Contains(bodyES, tc.wantES) {
				t.Errorf("ES GET %s missing %q", tc.path, tc.wantES)
			}

			recEN := getWithLang(t, router, tc.path, LangEN)
			if recEN.Code != http.StatusOK {
				t.Fatalf("EN GET %s status = %d", tc.path, recEN.Code)
			}
			bodyEN := recEN.Body.String()
			if tc.path != "/ticker" && !strings.Contains(bodyEN, `<html lang="en"`) {
				t.Errorf("EN GET %s missing <html lang=\"en\">", tc.path)
			}
			if !strings.Contains(bodyEN, tc.wantEN) {
				t.Errorf("EN GET %s missing %q", tc.path, tc.wantEN)
			}
		})
	}
}

func TestDateChartTickerAndRecapLocalization(t *testing.T) {
	t.Parallel()

	date := time.Date(2026, time.September, 6, 12, 0, 0, 0, time.UTC)
	if got := shortDate(LangES, date); got != "6 sep 2026" {
		t.Errorf("shortDate ES = %q, want 6 sep 2026", got)
	}
	if got := shortDate(LangEN, date); got != "Sep 6, 2026" {
		t.Errorf("shortDate EN = %q, want Sep 6, 2026", got)
	}

	if got := formatDateLong(LangES, date); got != "Domingo, 6 de septiembre" {
		t.Errorf("formatDateLong ES = %q", got)
	}
	if got := formatDateLong(LangEN, date); got != "Sunday, September 6" {
		t.Errorf("formatDateLong EN = %q", got)
	}

	// Chart dates follow language
	series := []NetWorthPoint{
		{Date: date, Complete: true, TotalMinor: 100000},
		{Date: date.AddDate(0, 0, 5), Complete: true, TotalMinor: 120000},
	}
	chartES := BuildNetWorthChartLang(series, "USD", 2, LangES)
	chartEN := BuildNetWorthChartLang(series, "USD", 2, LangEN)
	if chartES.StartLabel != "6 sep 2026" {
		t.Errorf("chartES StartLabel = %q, want 6 sep 2026", chartES.StartLabel)
	}
	if chartEN.StartLabel != "Sep 6, 2026" {
		t.Errorf("chartEN StartLabel = %q, want Sep 6, 2026", chartEN.StartLabel)
	}

	// Ticker note localization
	tx := TransactionView{
		ID: 1, Type: TransactionTypeTransfer, CurrencyCode: "USD",
		Transfer: &TransferDetail{SourceAccountName: "A", DestinationAccountName: "B", AmountFormatted: "5.00"},
	}
	if got := tickerTransactionLang(tx, LangES).Note; got != "TRANSFERENCIA" {
		t.Errorf("ticker ES note = %q, want TRANSFERENCIA", got)
	}
	if got := tickerTransactionLang(tx, LangEN).Note; got != "TRANSFER" {
		t.Errorf("ticker EN note = %q, want TRANSFER", got)
	}

	// Recap localization
	rec := sampleRecap()
	if got := recapTitleLang(LangES, rec); !strings.Contains(strings.ToLower(got), "oct") && !strings.Contains(strings.ToLower(got), "sep") {
		t.Errorf("unexpected ES recap title: %q", got)
	}
	if got := recapIndicatorLabelLang(LangEN, Indicator{Key: IndicatorNetWorth}); got != "Net worth" {
		t.Errorf("recapIndicatorLabelLang EN = %q, want Net worth", got)
	}
	if got := recapIndicatorVerdictLang(LangES, Indicator{Verdict: VerdictUnavailable}); got != "Sin datos" {
		t.Errorf("recapIndicatorVerdictLang ES = %q", got)
	}
	if got := recapIndicatorVerdictLang(LangEN, Indicator{Verdict: VerdictUnavailable}); got != "No data" {
		t.Errorf("recapIndicatorVerdictLang EN = %q", got)
	}

	// Savings help popover localization
	if got := savingsHelpLang(LangES, "fund").Title; got != "Fondo de ahorro" {
		t.Errorf("savingsHelpLang ES = %q", got)
	}
	if got := savingsHelpLang(LangEN, "fund").Title; got != "Savings fund" {
		t.Errorf("savingsHelpLang EN = %q", got)
	}
}

func TestConcurrentRequestsKeepLanguagesIsolated(t *testing.T) {
	t.Parallel()

	f := NewFakeServices()
	router := testRouter(t, f)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		lang := LangES
		want := `<html lang="es"`
		if i%2 == 1 {
			lang = LangEN
			want = `<html lang="en"`
		}
		wg.Add(1)
		go func(l Lang, expect string) {
			defer wg.Done()
			rec := getWithLang(t, router, "/settings", l)
			if rec.Code != http.StatusOK {
				t.Errorf("lang=%s status=%d", l, rec.Code)
				return
			}
			if !strings.Contains(rec.Body.String(), expect) {
				t.Errorf("lang=%s response missing %q", l, expect)
			}
		}(lang, want)
	}
	wg.Wait()
}
