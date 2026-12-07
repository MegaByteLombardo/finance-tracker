package creditcard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MegaByteLombardo/finance-tracker/internal/currency"
	"github.com/MegaByteLombardo/finance-tracker/internal/database"
	"github.com/MegaByteLombardo/finance-tracker/internal/money"
)

// LimitReason classifies why a credit limit changed (M8.2+, TD-098).
type LimitReason string

const (
	// LimitInitial is the card's starting credit limit.
	LimitInitial LimitReason = "INITIAL"
	// LimitIncrease is a real credit line expansion granted by the issuer.
	LimitIncrease LimitReason = "INCREASE"
	// LimitDecrease is a real credit line reduction.
	LimitDecrease LimitReason = "DECREASE"
	// LimitIndexation is a nominal re-expression from UVC/BCV devaluation on an INDEXED card.
	LimitIndexation LimitReason = "INDEXATION"
	// LimitCorrection fixes a previously mis-entered limit.
	LimitCorrection LimitReason = "CORRECTION"
)

// LimitReasons lists every valid limit change reason in display order.
func LimitReasons() []LimitReason {
	return []LimitReason{LimitInitial, LimitIncrease, LimitDecrease, LimitIndexation, LimitCorrection}
}

// Valid reports whether r is a known limit change reason.
func (r LimitReason) Valid() bool {
	for _, known := range LimitReasons() {
		if r == known {
			return true
		}
	}
	return false
}

// IsRealExpansion reports whether r represents an issuer credit-line change
// rather than indexation or data correction.
func (r LimitReason) IsRealExpansion() bool {
	return r == LimitIncrease || r == LimitDecrease
}

const maxLimitNotesLength = 255

// LimitEvent is one recorded credit limit fact (TD-098).
type LimitEvent struct {
	ID            int64
	CardAccountID int64
	EffectiveDate time.Time
	LimitMinor    int64
	Reason        LimitReason
	Notes         *string
	CreatedAt     time.Time
}

// LimitChangeInput is the user's input for recording or correcting a limit event.
type LimitChangeInput struct {
	EffectiveDate string
	Limit         string
	Reason        LimitReason
	Notes         *string
}

// ListLimitEvents returns every recorded limit event of a card, oldest first.
func (s *Service) ListLimitEvents(ctx context.Context, accountID int64) ([]LimitEvent, error) {
	if _, err := RequireCardTx(ctx, s.db, accountID); err != nil {
		return nil, err
	}
	return NewRepository(s.db).ListLimitEvents(ctx, accountID)
}

// GetLimitEvent returns a single limit event of a card.
func (s *Service) GetLimitEvent(ctx context.Context, accountID, eventID int64) (LimitEvent, error) {
	if _, err := RequireCardTx(ctx, s.db, accountID); err != nil {
		return LimitEvent{}, err
	}
	return NewRepository(s.db).GetLimitEvent(ctx, accountID, eventID)
}

// RecordLimitChange records a limit event and synchronizes credit_cards.credit_limit_minor
// to the chronologically latest event inside one transaction.
func (s *Service) RecordLimitChange(ctx context.Context, accountID int64, in LimitChangeInput) (LimitEvent, error) {
	var out LimitEvent
	err := s.inTx(ctx, "recording a credit limit change", func(exec database.DBTX) error {
		event, err := resolveLimitInput(ctx, exec, accountID, in, s.today(), 0)
		if err != nil {
			return err
		}
		out, err = insertAndSyncLimitEventTx(ctx, exec, accountID, event.EffectiveDate, event.LimitMinor, event.Reason, event.Notes, database.Now())
		return err
	})
	return out, err
}

// UpdateLimitEvent corrects an existing limit event and re-synchronizes
// credit_cards.credit_limit_minor.
func (s *Service) UpdateLimitEvent(ctx context.Context, accountID, eventID int64, in LimitChangeInput) (LimitEvent, error) {
	var out LimitEvent
	err := s.inTx(ctx, "correcting a credit limit event", func(exec database.DBTX) error {
		repo := NewRepository(exec)
		existing, err := repo.GetLimitEvent(ctx, accountID, eventID)
		if err != nil {
			return err
		}
		event, err := resolveLimitInput(ctx, exec, accountID, in, s.today(), eventID)
		if err != nil {
			return err
		}
		event.ID = existing.ID
		event.CreatedAt = existing.CreatedAt
		if err := repo.UpdateLimitEvent(ctx, event); err != nil {
			return err
		}
		if err := repo.syncCardLimitFromEventsTx(ctx, accountID, database.Now()); err != nil {
			return err
		}
		out = event
		return nil
	})
	return out, err
}

// DeleteLimitEvent removes a limit event and re-synchronizes credit_cards.credit_limit_minor
// to the latest remaining event (or NULL if none remain).
func (s *Service) DeleteLimitEvent(ctx context.Context, accountID, eventID int64) error {
	return s.inTx(ctx, "deleting a credit limit event", func(exec database.DBTX) error {
		if _, err := RequireCardTx(ctx, exec, accountID); err != nil {
			return err
		}
		repo := NewRepository(exec)
		if _, err := repo.GetLimitEvent(ctx, accountID, eventID); err != nil {
			return err
		}
		if err := repo.deleteLimitEvent(ctx, accountID, eventID); err != nil {
			return err
		}
		return repo.syncCardLimitFromEventsTx(ctx, accountID, database.Now())
	})
}

// RecordLimitEventTx inserts a limit event through an open transaction and
// synchronizes credit_cards.credit_limit_minor. Used by application workflows.
func RecordLimitEventTx(
	ctx context.Context, exec database.DBTX, accountID int64, effectiveDate time.Time,
	limitMinor int64, reason LimitReason, notes *string, today time.Time,
) (LimitEvent, error) {
	if _, err := RequireCardTx(ctx, exec, accountID); err != nil {
		return LimitEvent{}, err
	}
	repo := NewRepository(exec)
	card, err := repo.Get(ctx, accountID)
	if err != nil {
		return LimitEvent{}, err
	}
	normalizedNotes := normalizeLimitNotes(notes)
	if err := validateLimitEventParams(ctx, repo, card, effectiveDate, limitMinor, reason, normalizedNotes, today, 0); err != nil {
		return LimitEvent{}, err
	}
	return insertAndSyncLimitEventTx(ctx, exec, accountID, effectiveDate, limitMinor, reason, normalizedNotes, database.Now())
}

func resolveLimitInput(ctx context.Context, exec database.DBTX, accountID int64, in LimitChangeInput, today time.Time, excludeID int64) (LimitEvent, error) {
	acct, err := RequireCardTx(ctx, exec, accountID)
	if err != nil {
		return LimitEvent{}, err
	}
	repo := NewRepository(exec)
	card, err := repo.Get(ctx, accountID)
	if err != nil {
		return LimitEvent{}, err
	}
	dateStr := strings.TrimSpace(in.EffectiveDate)
	if dateStr == "" {
		return LimitEvent{}, fmt.Errorf("%w: an effective date is required, as YYYY-MM-DD", ErrInvalidLimitEvent)
	}
	effDate, err := database.ParseDate(dateStr)
	if err != nil {
		return LimitEvent{}, fmt.Errorf("%w: date %q is not YYYY-MM-DD", ErrInvalidLimitEvent, dateStr)
	}
	cur, err := currency.NewRepository(exec).Get(ctx, acct.CurrencyCode)
	if err != nil {
		return LimitEvent{}, fmt.Errorf("looking up currency %q: %w", acct.CurrencyCode, err)
	}
	limitMinor, err := money.Parse(strings.TrimSpace(in.Limit), cur.MinorUnit)
	if err != nil {
		return LimitEvent{}, fmt.Errorf("%w: %s", ErrInvalidLimitEvent, err.Error())
	}
	reason := LimitReason(strings.ToUpper(strings.TrimSpace(string(in.Reason))))
	notes := normalizeLimitNotes(in.Notes)
	if err := validateLimitEventParams(ctx, repo, card, effDate, limitMinor, reason, notes, today, excludeID); err != nil {
		return LimitEvent{}, err
	}
	return LimitEvent{
		CardAccountID: accountID,
		EffectiveDate: effDate,
		LimitMinor:    limitMinor,
		Reason:        reason,
		Notes:         notes,
	}, nil
}

func validateLimitEventParams(
	ctx context.Context, repo *Repository, card Card, effDate time.Time,
	limitMinor int64, reason LimitReason, notes *string, today time.Time, excludeID int64,
) error {
	if effDate.After(today) {
		return fmt.Errorf("%w: the effective date cannot be after today", ErrInvalidLimitEvent)
	}
	if limitMinor <= 0 {
		return fmt.Errorf("%w: the credit limit must be greater than zero", ErrInvalidLimitEvent)
	}
	if !reason.Valid() {
		return fmt.Errorf("%w: unknown reason %q", ErrInvalidLimitEvent, reason)
	}
	if reason == LimitIndexation && card.Denomination != Indexed {
		return ErrNotIndexedCard
	}
	if notes != nil && len([]rune(*notes)) > maxLimitNotesLength {
		return fmt.Errorf("%w: notes must be at most %d characters", ErrInvalidLimitEvent, maxLimitNotesLength)
	}

	if reason == LimitIncrease || reason == LimitDecrease {
		events, err := repo.ListLimitEvents(ctx, card.AccountID)
		if err != nil {
			return err
		}
		var prev *LimitEvent
		for i := range events {
			if events[i].ID == excludeID {
				continue
			}
			if events[i].EffectiveDate.After(effDate) {
				break
			}
			if events[i].EffectiveDate.Equal(effDate) && excludeID > 0 && events[i].ID > excludeID {
				break
			}
			prev = &events[i]
		}
		if prev != nil {
			if reason == LimitIncrease && limitMinor <= prev.LimitMinor {
				return fmt.Errorf("%w: an increase must be greater than the preceding limit", ErrInvalidLimitEvent)
			}
			if reason == LimitDecrease && limitMinor >= prev.LimitMinor {
				return fmt.Errorf("%w: a decrease must be smaller than the preceding limit", ErrInvalidLimitEvent)
			}
		}
	}
	return nil
}

func normalizeLimitNotes(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func insertAndSyncLimitEventTx(
	ctx context.Context, exec database.DBTX, accountID int64, effectiveDate time.Time,
	limitMinor int64, reason LimitReason, notes *string, now time.Time,
) (LimitEvent, error) {
	repo := NewRepository(exec)
	event := LimitEvent{
		CardAccountID: accountID,
		EffectiveDate: effectiveDate,
		LimitMinor:    limitMinor,
		Reason:        reason,
		Notes:         notes,
		CreatedAt:     now,
	}
	id, err := repo.InsertLimitEvent(ctx, event)
	if err != nil {
		return LimitEvent{}, err
	}
	event.ID = id
	if err := repo.syncCardLimitFromEventsTx(ctx, accountID, now); err != nil {
		return LimitEvent{}, err
	}
	return event, nil
}

func syncLimitFromTermsUpdateTx(ctx context.Context, exec database.DBTX, accountID int64, previous, next *int64, today time.Time) error {
	if previous == nil && next == nil {
		return nil
	}
	if previous != nil && next != nil && *previous == *next {
		return nil
	}
	repo := NewRepository(exec)
	now := database.Now()
	if previous == nil && next != nil {
		_, err := insertAndSyncLimitEventTx(ctx, exec, accountID, today, *next, LimitInitial, nil, now)
		return err
	}
	if next == nil {
		events, err := repo.ListLimitEvents(ctx, accountID)
		if err != nil {
			return err
		}
		if len(events) > 1 {
			return fmt.Errorf("%w: clear or edit limit history on the card's limit history page", ErrInvalidLimitEvent)
		}
		if len(events) == 1 {
			if err := repo.deleteLimitEvent(ctx, accountID, events[0].ID); err != nil {
				return err
			}
		}
		return repo.syncCardLimitFromEventsTx(ctx, accountID, now)
	}
	note := "Actualizado desde condiciones de la tarjeta"
	_, err := insertAndSyncLimitEventTx(ctx, exec, accountID, today, *next, LimitCorrection, &note, now)
	return err
}

// Repository methods for credit_limit_events.

// ListLimitEvents returns all limit events for a card ordered chronologically.
func (r *Repository) ListLimitEvents(ctx context.Context, accountID int64) (_ []LimitEvent, err error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, card_account_id, effective_date, limit_minor, reason, notes, created_at
		  FROM credit_limit_events
		 WHERE card_account_id = ?
		 ORDER BY effective_date ASC, id ASC`, accountID)
	if err != nil {
		return nil, fmt.Errorf("listing credit limit events of card %d: %w", accountID, err)
	}
	defer func() {
		if cerr := rows.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("closing limit event rows: %w", cerr))
		}
	}()
	out := make([]LimitEvent, 0)
	for rows.Next() {
		ev, err := scanLimitEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("reading credit limit event: %w", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating credit limit events: %w", err)
	}
	return out, nil
}

// GetLimitEvent returns a single limit event of a card.
func (r *Repository) GetLimitEvent(ctx context.Context, accountID, eventID int64) (LimitEvent, error) {
	ev, err := scanLimitEvent(r.db.QueryRowContext(ctx, `
		SELECT id, card_account_id, effective_date, limit_minor, reason, notes, created_at
		  FROM credit_limit_events
		 WHERE id = ? AND card_account_id = ?`, eventID, accountID))
	if errors.Is(err, sql.ErrNoRows) {
		return LimitEvent{}, fmt.Errorf("limit event %d of card %d: %w", eventID, accountID, ErrLimitEventNotFound)
	}
	if err != nil {
		return LimitEvent{}, fmt.Errorf("reading limit event %d: %w", eventID, err)
	}
	return ev, nil
}

// InsertLimitEvent inserts a limit event row and returns its id.
func (r *Repository) InsertLimitEvent(ctx context.Context, e LimitEvent) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO credit_limit_events (card_account_id, effective_date, limit_minor, reason, notes, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		e.CardAccountID, database.FormatDate(e.EffectiveDate), e.LimitMinor, string(e.Reason), e.Notes, database.FormatTime(e.CreatedAt))
	if err != nil {
		return 0, fmt.Errorf("inserting credit limit event for card %d: %w", e.CardAccountID, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("reading inserted limit event id: %w", err)
	}
	return id, nil
}

// UpdateLimitEvent updates an existing limit event row.
func (r *Repository) UpdateLimitEvent(ctx context.Context, e LimitEvent) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE credit_limit_events
		   SET effective_date = ?, limit_minor = ?, reason = ?, notes = ?
		 WHERE id = ? AND card_account_id = ?`,
		database.FormatDate(e.EffectiveDate), e.LimitMinor, string(e.Reason), e.Notes, e.ID, e.CardAccountID)
	if err != nil {
		return fmt.Errorf("updating credit limit event %d: %w", e.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking limit event rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("limit event %d of card %d: %w", e.ID, e.CardAccountID, ErrLimitEventNotFound)
	}
	return nil
}

func (r *Repository) deleteLimitEvent(ctx context.Context, accountID, eventID int64) error {
	res, err := r.db.ExecContext(ctx, `
		DELETE FROM credit_limit_events
		 WHERE id = ? AND card_account_id = ?`, eventID, accountID)
	if err != nil {
		return fmt.Errorf("deleting credit limit event %d: %w", eventID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking deleted limit event rows: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("limit event %d of card %d: %w", eventID, accountID, ErrLimitEventNotFound)
	}
	return nil
}

func (r *Repository) syncCardLimitFromEventsTx(ctx context.Context, accountID int64, now time.Time) error {
	var latest sql.NullInt64
	err := r.db.QueryRowContext(ctx, `
		SELECT limit_minor
		  FROM credit_limit_events
		 WHERE card_account_id = ?
		 ORDER BY effective_date DESC, id DESC
		 LIMIT 1`, accountID).Scan(&latest)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("reading latest credit limit event of card %d: %w", accountID, err)
	}
	var limit any
	if latest.Valid {
		limit = latest.Int64
	}
	if _, err := r.db.ExecContext(ctx, `
		UPDATE credit_cards
		   SET credit_limit_minor = ?, updated_at = ?
		 WHERE account_id = ?`, limit, database.FormatTime(now), accountID); err != nil {
		return fmt.Errorf("synchronizing credit limit of card %d: %w", accountID, err)
	}
	return nil
}

func scanLimitEvent(s scanner) (LimitEvent, error) {
	var (
		ev        LimitEvent
		dateStr   string
		reasonStr string
		notes     sql.NullString
		createdAt string
	)
	if err := s.Scan(&ev.ID, &ev.CardAccountID, &dateStr, &ev.LimitMinor, &reasonStr, &notes, &createdAt); err != nil {
		return LimitEvent{}, err
	}
	var err error
	if ev.EffectiveDate, err = database.ParseDate(dateStr); err != nil {
		return LimitEvent{}, fmt.Errorf("limit event %d effective_date: %w", ev.ID, err)
	}
	ev.Reason = LimitReason(reasonStr)
	if notes.Valid {
		v := notes.String
		ev.Notes = &v
	}
	if ev.CreatedAt, err = database.ParseTime(createdAt); err != nil {
		return LimitEvent{}, fmt.Errorf("limit event %d created_at: %w", ev.ID, err)
	}
	return ev, nil
}
