package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
)

// M8.2+: manual adjustments for INDEXED cards and credit limit history.

// CardIndexAdjustmentForm is /cards/{id}/index-adjustment.
type CardIndexAdjustmentForm struct {
	RequestKey    string
	Card          CreditCardView
	EffectiveDate string
	NewLimit      string
	DebtMode      string
	DebtAmount    string
	Notes         string
	FormErrors
}

// MinorUnit is the scale of the card's currency.
func (f CardIndexAdjustmentForm) MinorUnit() int { return f.Card.MinorUnit }

// CardIndexAdjustmentEditForm is /cards/{id}/index-adjustments/{tid}/edit.
type CardIndexAdjustmentEditForm struct {
	ReturnTo      string
	Card          CreditCardView
	TransactionID int64
	Amount        string
	EffectiveDate string
	Description   string
	FormErrors
}

// MinorUnit is the scale of the card's currency.
func (f CardIndexAdjustmentEditForm) MinorUnit() int { return f.Card.MinorUnit }

// CardLimitForm is the creation/edit form for credit limit events.
type CardLimitForm struct {
	EffectiveDate string
	Limit         string
	Reason        string
	Notes         string
	Reasons       []string
	FormErrors
}

// CardLimitsPage is /cards/{id}/limits.
type CardLimitsPage struct {
	Evaluation CardLimitEvaluationView
	Form       CardLimitForm
}

// MinorUnit is the scale of the card's currency.
func (p CardLimitsPage) MinorUnit() int { return p.Evaluation.Card.MinorUnit }

// CardLimitEditPage is /cards/{id}/limits/{eid}/edit.
type CardLimitEditPage struct {
	Card    CreditCardView
	EventID int64
	Form    CardLimitForm
}

// MinorUnit is the scale of the card's currency.
func (p CardLimitEditPage) MinorUnit() int { return p.Card.MinorUnit }

// handleNewCardIndexAdjustment serves GET /cards/{id}/index-adjustment.
func handleNewCardIndexAdjustment(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		key, err := newRequestKey()
		if err != nil {
			logger.Error("generating request key", slog.Any("error", err))
			http.Error(w, "Failed to prepare the form", http.StatusInternalServerError)
			return
		}
		form := CardIndexAdjustmentForm{
			RequestKey:    key,
			Card:          card,
			EffectiveDate: TodayDate(),
			DebtMode:      "NEW_DEBT",
			FormErrors:    FormErrors{},
		}
		render(w, r, logger, renderer, http.StatusOK, "cards/index_adjustment.html",
			PageData{Title: "Ajuste por indexación · " + card.Name, ActiveNav: NavCards, Data: form})
	}
}

// handleRecordCardIndexAdjustment serves POST /cards/{id}/index-adjustment.
func handleRecordCardIndexAdjustment(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form data", http.StatusBadRequest)
			return
		}
		mode := strings.TrimSpace(r.FormValue("debt_mode"))
		if mode != "DELTA" {
			mode = "NEW_DEBT"
		}
		form := CardIndexAdjustmentForm{
			RequestKey:    r.FormValue("request_key"),
			Card:          card,
			EffectiveDate: strings.TrimSpace(r.FormValue("effective_date")),
			NewLimit:      strings.TrimSpace(r.FormValue("new_limit")),
			DebtMode:      mode,
			DebtAmount:    strings.TrimSpace(r.FormValue("debt_amount")),
			Notes:         strings.TrimSpace(r.FormValue("notes")),
			FormErrors:    FormErrors{},
		}
		if form.EffectiveDate == "" {
			form.FormErrors["effective_date"] = "Indica la fecha efectiva del ajuste."
		}
		if form.NewLimit == "" && form.DebtAmount == "" {
			form.FormErrors["general"] = "Indica un nuevo límite, un ajuste de deuda, o ambos."
		}

		status := http.StatusUnprocessableEntity
		if len(form.FormErrors) == 0 {
			_, err := svcs.Cards.RecordIndexAdjustment(r.Context(), RecordIndexAdjustmentInput{
				RequestKey:    form.RequestKey,
				CardAccountID: card.AccountID,
				EffectiveDate: form.EffectiveDate,
				NewLimit:      OptionalString(form.NewLimit),
				DebtMode:      form.DebtMode,
				DebtAmount:    OptionalString(form.DebtAmount),
				Notes:         OptionalString(form.Notes),
			})
			if err == nil {
				redirectTo(w, r, cardsPath+"/"+strconv.FormatInt(card.AccountID, 10))
				return
			}
			logger.Warn("recording index adjustment", slog.Any("error", err))
			status = cardErrorMessage(err, form.FormErrors)
			if errors.Is(err, ErrInvalidAmount) {
				delete(form.FormErrors, "amount")
				form.FormErrors["debt_amount"] = "Revisa el monto de deuda para la moneda de la tarjeta."
			}
			if errors.Is(err, ErrInvalidLimitEvent) {
				delete(form.FormErrors, "general")
				form.FormErrors["new_limit"] = "El nuevo límite debe ser un monto positivo en " + card.CurrencyCode + "."
			}
		}
		render(w, r, logger, renderer, status, "cards/index_adjustment.html",
			PageData{Title: "Ajuste por indexación · " + card.Name, ActiveNav: NavCards, Data: form})
	}
}

func indexAdjustmentFromPath(w http.ResponseWriter, r *http.Request, logger *slog.Logger, svcs *Services, card CreditCardView) (TransactionView, bool) {
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil || tid <= 0 {
		http.NotFound(w, r)
		return TransactionView{}, false
	}
	tx, err := svcs.Ledger.GetTransaction(r.Context(), tid)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return TransactionView{}, false
	}
	if err != nil {
		logger.Error("loading index adjustment", slog.Any("error", err))
		http.Error(w, "Failed to load adjustment", http.StatusInternalServerError)
		return TransactionView{}, false
	}
	if tx.Type != TransactionTypeIndexAdjustment || tx.AccountID != card.AccountID {
		http.NotFound(w, r)
		return TransactionView{}, false
	}
	return tx, true
}

// handleEditCardIndexAdjustment serves GET /cards/{id}/index-adjustments/{tid}/edit.
func handleEditCardIndexAdjustment(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		tx, ok := indexAdjustmentFromPath(w, r, logger, svcs, card)
		if !ok {
			return
		}
		form := CardIndexAdjustmentEditForm{
			ReturnTo:      returnTo(r, cardsPath+"/"+strconv.FormatInt(card.AccountID, 10)),
			Card:          card,
			TransactionID: tx.ID,
			Amount:        tx.AmountFormatted,
			EffectiveDate: tx.EffectiveDate.Format("2006-01-02"),
			FormErrors:    FormErrors{},
		}
		if tx.Description != nil {
			form.Description = *tx.Description
		}
		render(w, r, logger, renderer, http.StatusOK, "cards/index_adjustment_edit.html",
			PageData{Title: "Corregir ajuste · " + card.Name, ActiveNav: NavCards, Data: form})
	}
}

// handleUpdateCardIndexAdjustment serves POST /cards/{id}/index-adjustments/{tid}.
func handleUpdateCardIndexAdjustment(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		tx, ok := indexAdjustmentFromPath(w, r, logger, svcs, card)
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form data", http.StatusBadRequest)
			return
		}
		back := returnTo(r, cardsPath+"/"+strconv.FormatInt(card.AccountID, 10))
		form := CardIndexAdjustmentEditForm{
			ReturnTo:      back,
			Card:          card,
			TransactionID: tx.ID,
			Amount:        strings.TrimSpace(r.FormValue("amount")),
			EffectiveDate: strings.TrimSpace(r.FormValue("effective_date")),
			Description:   strings.TrimSpace(r.FormValue("description")),
			FormErrors:    FormErrors{},
		}
		if form.Amount == "" {
			form.FormErrors["amount"] = "Indica el monto del ajuste (no cero)."
		}
		if form.EffectiveDate == "" {
			form.FormErrors["effective_date"] = "Indica la fecha efectiva."
		}
		status := http.StatusUnprocessableEntity
		if len(form.FormErrors) == 0 {
			_, err := svcs.Cards.UpdateIndexAdjustment(r.Context(), tx.ID, UpdateIndexAdjustmentInput{
				Amount:        form.Amount,
				Description:   OptionalString(form.Description),
				EffectiveDate: form.EffectiveDate,
			})
			if err == nil {
				redirectTo(w, r, back)
				return
			}
			logger.Warn("updating index adjustment", slog.Any("error", err))
			status = cardErrorMessage(err, form.FormErrors)
		}
		render(w, r, logger, renderer, status, "cards/index_adjustment_edit.html",
			PageData{Title: "Corregir ajuste · " + card.Name, ActiveNav: NavCards, Data: form})
	}
}

func defaultLimitReasons(card CreditCardView) []string {
	if card.Denomination == "INDEXED" {
		return []string{"INCREASE", "DECREASE", "INITIAL", "INDEXATION", "CORRECTION"}
	}
	return []string{"INCREASE", "DECREASE", "INITIAL", "CORRECTION"}
}

// handleCardLimits serves GET /cards/{id}/limits.
func handleCardLimits(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		eval, err := svcs.Cards.LimitEvaluation(r.Context(), card.AccountID)
		if err != nil {
			logger.Error("loading credit limit evaluation", slog.Any("error", err))
			http.Error(w, "Failed to load limit history", http.StatusInternalServerError)
			return
		}
		page := CardLimitsPage{
			Evaluation: eval,
			Form: CardLimitForm{
				EffectiveDate: TodayDate(),
				Reason:        "INCREASE",
				Reasons:       defaultLimitReasons(card),
				FormErrors:    FormErrors{},
			},
		}
		render(w, r, logger, renderer, http.StatusOK, "cards/limits.html",
			PageData{Title: "Límite e histórico · " + card.Name, ActiveNav: NavCards, Data: page})
	}
}

// handleRecordCardLimit serves POST /cards/{id}/limits.
func handleRecordCardLimit(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form data", http.StatusBadRequest)
			return
		}
		form := CardLimitForm{
			EffectiveDate: strings.TrimSpace(r.FormValue("effective_date")),
			Limit:         strings.TrimSpace(r.FormValue("limit")),
			Reason:        strings.TrimSpace(r.FormValue("reason")),
			Notes:         strings.TrimSpace(r.FormValue("notes")),
			Reasons:       defaultLimitReasons(card),
			FormErrors:    FormErrors{},
		}
		if form.EffectiveDate == "" {
			form.FormErrors["effective_date"] = "Indica la fecha efectiva."
		}
		if form.Limit == "" {
			form.FormErrors["limit"] = "Indica el nuevo límite."
		}
		if form.Reason == "" {
			form.Reason = "INCREASE"
		}

		status := http.StatusUnprocessableEntity
		if len(form.FormErrors) == 0 {
			err := svcs.Cards.RecordLimitChange(r.Context(), card.AccountID, CardLimitChangeInput{
				EffectiveDate: form.EffectiveDate,
				Limit:         form.Limit,
				Reason:        form.Reason,
				Notes:         OptionalString(form.Notes),
			})
			if err == nil {
				redirectTo(w, r, cardsPath+"/"+strconv.FormatInt(card.AccountID, 10)+"/limits")
				return
			}
			logger.Warn("recording limit change", slog.Any("error", err))
			status = cardErrorMessage(err, form.FormErrors)
		}
		eval, err := svcs.Cards.LimitEvaluation(r.Context(), card.AccountID)
		if err != nil {
			logger.Error("loading credit limit evaluation", slog.Any("error", err))
			http.Error(w, "Failed to load limit history", http.StatusInternalServerError)
			return
		}
		render(w, r, logger, renderer, status, "cards/limits.html",
			PageData{Title: "Límite e histórico · " + card.Name, ActiveNav: NavCards, Data: CardLimitsPage{Evaluation: eval, Form: form}})
	}
}

// handleEditCardLimit serves GET /cards/{id}/limits/{eid}/edit.
func handleEditCardLimit(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(r.PathValue("eid"), 10, 64)
		if err != nil || eid <= 0 {
			http.NotFound(w, r)
			return
		}
		ev, err := svcs.Cards.LimitEvent(r.Context(), card.AccountID, eid)
		if errors.Is(err, ErrLimitEventNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			logger.Error("loading limit event", slog.Any("error", err))
			http.Error(w, "Failed to load limit event", http.StatusInternalServerError)
			return
		}
		form := CardLimitForm{
			EffectiveDate: ev.EffectiveDate.Format("2006-01-02"),
			Limit:         ev.LimitFormatted,
			Reason:        ev.Reason,
			Reasons:       defaultLimitReasons(card),
			FormErrors:    FormErrors{},
		}
		if ev.Notes != nil {
			form.Notes = *ev.Notes
		}
		render(w, r, logger, renderer, http.StatusOK, "cards/limit_edit.html",
			PageData{Title: "Corregir límite · " + card.Name, ActiveNav: NavCards,
				Data: CardLimitEditPage{Card: card, EventID: eid, Form: form}})
	}
}

// handleUpdateCardLimit serves POST /cards/{id}/limits/{eid}.
func handleUpdateCardLimit(logger *slog.Logger, renderer *Renderer, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(r.PathValue("eid"), 10, 64)
		if err != nil || eid <= 0 {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form data", http.StatusBadRequest)
			return
		}
		form := CardLimitForm{
			EffectiveDate: strings.TrimSpace(r.FormValue("effective_date")),
			Limit:         strings.TrimSpace(r.FormValue("limit")),
			Reason:        strings.TrimSpace(r.FormValue("reason")),
			Notes:         strings.TrimSpace(r.FormValue("notes")),
			Reasons:       defaultLimitReasons(card),
			FormErrors:    FormErrors{},
		}
		if form.EffectiveDate == "" {
			form.FormErrors["effective_date"] = "Indica la fecha efectiva."
		}
		if form.Limit == "" {
			form.FormErrors["limit"] = "Indica el límite."
		}
		status := http.StatusUnprocessableEntity
		if len(form.FormErrors) == 0 {
			err := svcs.Cards.UpdateLimitEvent(r.Context(), card.AccountID, eid, CardLimitChangeInput{
				EffectiveDate: form.EffectiveDate,
				Limit:         form.Limit,
				Reason:        form.Reason,
				Notes:         OptionalString(form.Notes),
			})
			if err == nil {
				redirectTo(w, r, cardsPath+"/"+strconv.FormatInt(card.AccountID, 10)+"/limits")
				return
			}
			logger.Warn("updating limit event", slog.Any("error", err))
			status = cardErrorMessage(err, form.FormErrors)
		}
		render(w, r, logger, renderer, status, "cards/limit_edit.html",
			PageData{Title: "Corregir límite · " + card.Name, ActiveNav: NavCards,
				Data: CardLimitEditPage{Card: card, EventID: eid, Form: form}})
	}
}

// handleDeleteCardLimit serves POST /cards/{id}/limits/{eid}/delete.
func handleDeleteCardLimit(logger *slog.Logger, svcs *Services) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card, ok := cardFromPath(w, r, logger, svcs)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(r.PathValue("eid"), 10, 64)
		if err != nil || eid <= 0 {
			http.NotFound(w, r)
			return
		}
		err = svcs.Cards.DeleteLimitEvent(r.Context(), card.AccountID, eid)
		if errors.Is(err, ErrLimitEventNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			logger.Error("deleting limit event", slog.Any("error", err))
			http.Error(w, "Failed to delete limit event", http.StatusInternalServerError)
			return
		}
		redirectTo(w, r, cardsPath+"/"+strconv.FormatInt(card.AccountID, 10)+"/limits")
	}
}
