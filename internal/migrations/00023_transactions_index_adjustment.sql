-- +goose NO TRANSACTION
-- +goose Up

-- Admit INDEX_ADJUSTMENT as a transaction_type (M8.2+, TD-097, resolves D-6).
--
--   An INDEXED credit card (UVC / BCV-indexed) has its VES debt re-expressed by
--   the issuer over time, independently of new purchases or charges. Storing that
--   re-expression as EXPENSE would distort M6 cash-flow spending and forbid
--   downward adjustments; INDEX_ADJUSTMENT carries no category and no payment
--   method (like OPENING_BALANCE, TRANSFER and FX_EXCHANGE), moves the card's
--   ledger balance with a non-zero signed amount, and stays out of ListFlows.
--
-- Because transaction_type is enforced by a table CHECK and transactions is a
-- parent table referenced by account_movements, M7 savings tables and M8 card
-- tables, this follows SQLite's twelve-step rebuild procedure (TD-088).

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TEMP TABLE m00023_guard (
    guard TEXT    NOT NULL,
    ok    INTEGER NOT NULL CHECK (ok = 1)
);

INSERT INTO m00023_guard (guard, ok) VALUES ('legacy_alter_table', (SELECT legacy_alter_table FROM pragma_legacy_alter_table) IS 0);
INSERT INTO m00023_guard (guard, ok) VALUES ('foreign_keys_off', (SELECT foreign_keys FROM pragma_foreign_keys) IS 0);

CREATE TABLE transactions_new (
    id                INTEGER NOT NULL PRIMARY KEY,

    transaction_type  TEXT    NOT NULL
                              CHECK (transaction_type IN ('INCOME', 'EXPENSE', 'OPENING_BALANCE',
                                                          'TRANSFER', 'FX_EXCHANGE', 'REFUND',
                                                          'INDEX_ADJUSTMENT')),

    category_id       INTEGER REFERENCES categories(id)
                              ON DELETE RESTRICT
                              ON UPDATE RESTRICT,

    payment_method_id INTEGER REFERENCES payment_methods(id)
                              ON DELETE RESTRICT
                              ON UPDATE RESTRICT,

    description       TEXT    CHECK (description IS NULL
                                     OR length(trim(description)) BETWEEN 1 AND 255),

    effective_date    TEXT    NOT NULL
                              CHECK (effective_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
                                     AND date(effective_date) IS effective_date),

    created_at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
                              CHECK (created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),

    updated_at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
                              CHECK (updated_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),

    CHECK (
        (transaction_type IN ('INCOME', 'EXPENSE', 'REFUND')
            AND category_id       IS NOT NULL
            AND payment_method_id IS NOT NULL)
        OR
        (transaction_type IN ('OPENING_BALANCE', 'TRANSFER', 'FX_EXCHANGE', 'INDEX_ADJUSTMENT')
            AND category_id       IS NULL
            AND payment_method_id IS NULL)
    )
) STRICT;

INSERT INTO transactions_new (id, transaction_type, category_id, payment_method_id, description,
                              effective_date, created_at, updated_at)
SELECT id, transaction_type, category_id, payment_method_id, description,
       effective_date, created_at, updated_at
  FROM transactions;

INSERT INTO m00023_guard (guard, ok) VALUES ('transactions_copied', (SELECT count(*) FROM transactions_new) IS (SELECT count(*) FROM transactions));

DROP TABLE transactions;
ALTER TABLE transactions_new RENAME TO transactions;

CREATE INDEX idx_transactions_effective_date    ON transactions(effective_date, id);
CREATE INDEX idx_transactions_category_id       ON transactions(category_id);
CREATE INDEX idx_transactions_payment_method_id ON transactions(payment_method_id);

INSERT INTO m00023_guard (guard, ok) VALUES ('foreign_key_check', (SELECT count(*) FROM pragma_foreign_key_check) IS 0);
INSERT INTO m00023_guard (guard, ok) VALUES ('integrity_check', (SELECT group_concat(integrity_check) FROM pragma_integrity_check) IS 'ok');

DROP TABLE temp.m00023_guard;

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down

-- FORWARD-ONLY (TD-038, TD-088). Once INDEX_ADJUSTMENT transactions exist,
-- rolling back the CHECK constraint cannot preserve them without deleting real
-- debt adjustments or relabelling them. Restore the pre-migration snapshot
-- instead.
SELECT 'forward-only migration: restore the pre-migration backup instead'
  FROM this_migration_is_forward_only_restore_the_pre_migration_backup;
