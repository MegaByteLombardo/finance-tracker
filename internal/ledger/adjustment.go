package ledger

import (
	"context"
	"fmt"

	"github.com/MegaByteLombardo/finance-tracker/internal/account"
	"github.com/MegaByteLombardo/finance-tracker/internal/database"
)

// RecordIndexAdjustmentTx records a manual UVC/devaluation debt re-expression
// on a liability account through exec (M8.2+, TD-097). The caller owns the
// transaction and any card-level checks (such as Denomination == INDEXED).
func RecordIndexAdjustmentTx(ctx context.Context, exec database.DBTX, in RecordIndexAdjustmentInput) (TransactionView, error) {
	acct, err := resolveAccount(ctx, exec, in.AccountID)
	if err != nil {
		return TransactionView{}, err
	}
	if acct.Type.Nature() != account.Liability {
		return TransactionView{}, fmt.Errorf("%w: %q is %s; index adjustments apply to liability accounts only",
			ErrInvalidInput, acct.Name, acct.Type)
	}
	view, err := recordTx(ctx, exec, recordRequest{
		txType:        IndexAdjustment,
		accountID:     in.AccountID,
		amount:        in.Amount,
		description:   in.Description,
		effectiveDate: in.EffectiveDate,
	})
	if err != nil {
		return TransactionView{}, err
	}
	return *view, nil
}

// UpdateIndexAdjustmentTx corrects an existing INDEX_ADJUSTMENT transaction.
// Its type and account cannot change (TD-045).
func UpdateIndexAdjustmentTx(ctx context.Context, exec database.DBTX, id int64, in UpdateIndexAdjustmentInput) (TransactionView, error) {
	view, err := updateTx(ctx, exec, id, func(ctx context.Context, exec database.DBTX, current Transaction) (recordRequest, error) {
		if current.Type != IndexAdjustment {
			return recordRequest{}, fmt.Errorf(
				"%w: transaction %d is %s, not an index adjustment", ErrTypeChangeNotAllowed, id, current.Type)
		}
		movement, err := NewRepository(exec).GetMovementFor(ctx, id)
		if err != nil {
			return recordRequest{}, err
		}
		return recordRequest{
			txType:        IndexAdjustment,
			accountID:     movement.AccountID,
			amount:        in.Amount,
			description:   in.Description,
			effectiveDate: in.EffectiveDate,
		}, nil
	}, false)
	if err != nil {
		return TransactionView{}, err
	}
	return *view, nil
}
