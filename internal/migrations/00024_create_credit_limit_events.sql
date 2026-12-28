-- +goose Up

-- Credit limit history as typed facts (M8.2+, TD-098).
--
-- Distinguishes real credit line increases and decreases (INCREASE / DECREASE)
-- from UVC/devaluation indexation adjustments (INDEXATION) and data
-- corrections (CORRECTION). Whenever events are written, Go synchronizes
-- credit_cards.credit_limit_minor in the same transaction to the latest event.
CREATE TABLE credit_limit_events (
    id              INTEGER NOT NULL PRIMARY KEY,

    card_account_id INTEGER NOT NULL
                            REFERENCES credit_cards(account_id)
                            ON DELETE RESTRICT
                            ON UPDATE RESTRICT,

    effective_date  TEXT    NOT NULL
                            CHECK (effective_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
                                   AND date(effective_date) IS effective_date),

    limit_minor     INTEGER NOT NULL
                            CHECK (limit_minor > 0),

    reason          TEXT    NOT NULL
                            CHECK (reason IN ('INITIAL', 'INCREASE', 'DECREASE', 'INDEXATION', 'CORRECTION')),

    notes           TEXT    CHECK (notes IS NULL OR length(trim(notes)) BETWEEN 1 AND 255),

    created_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
                            CHECK (created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z')
) STRICT;

CREATE INDEX idx_credit_limit_events_card_date
    ON credit_limit_events(card_account_id, effective_date, id);

-- Seed initial events for any existing credit cards that already stated a limit.
INSERT INTO credit_limit_events (card_account_id, effective_date, limit_minor, reason, notes, created_at)
SELECT account_id, substr(created_at, 1, 10), credit_limit_minor, 'INITIAL', NULL, created_at
  FROM credit_cards
 WHERE credit_limit_minor IS NOT NULL;

-- +goose Down

DROP INDEX idx_credit_limit_events_card_date;
DROP TABLE credit_limit_events;
