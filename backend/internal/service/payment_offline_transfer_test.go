//go:build unit

package service

import (
	"context"
	"fmt"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

type offlineTransferTestUserRepo struct {
	UserRepository
	creditFails bool
}

func (r offlineTransferTestUserRepo) UpdateBalance(ctx context.Context, userID int64, amount float64) error {
	tx := dbent.TxFromContext(ctx)
	if tx == nil {
		return fmt.Errorf("balance update is outside the order transaction")
	}
	if err := tx.User.UpdateOneID(userID).AddBalance(amount).Exec(ctx); err != nil {
		return err
	}
	if r.creditFails {
		return fmt.Errorf("forced balance update failure")
	}
	return nil
}

func TestOfflineTransferCreditsOnceAndReportsWhatWasReceived(t *testing.T) {
	t.Setenv("BILLING_CURRENCY", "CNY")
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)
	user := client.User.Create().SetEmail("offline@example.test").SetPasswordHash("hash").SetBalance(5).SaveX(ctx)
	repo := &offlineTransferTestUserRepo{}
	svc := &PaymentService{entClient: client, userRepo: repo}
	req := OfflineTransferRequest{UserID: user.ID, CreditedAmount: 110, ReceivedAmount: 100, TransferReference: "example-001"}

	order, err := svc.RecordOfflineTransfer(ctx, req, user.ID)
	require.NoError(t, err)
	require.Equal(t, OfflineTransferPaymentType, order.PaymentType)
	require.Equal(t, "CNY", PaymentOrderCurrency(order))
	require.Equal(t, OrderStatusCompleted, order.Status)
	retry, err := svc.RecordOfflineTransfer(ctx, req, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.ID, retry.ID)
	require.Equal(t, 115.0, client.User.GetX(ctx, user.ID).Balance)
	require.Equal(t, 1, client.PaymentOrder.Query().CountX(ctx))
	require.Equal(t, 1, client.RedeemCode.Query().CountX(ctx))
	require.Equal(t, 1, client.PaymentAuditLog.Query().CountX(ctx))

	stats, err := svc.GetDashboardStats(ctx, 30)
	require.NoError(t, err)
	require.Equal(t, 100.0, stats.TotalAmount["CNY"])
	_, err = svc.VerifyOrderPublic(ctx, order.OutTradeNo)
	require.ErrorContains(t, err, "order not found")

	conflicting := req
	conflicting.ReceivedAmount = 99
	_, err = svc.RecordOfflineTransfer(ctx, conflicting, user.ID)
	require.ErrorContains(t, err, "already been used")

	// A failed credit must roll back the new order and any balance change.
	req.TransferReference = "example-002"
	repo.creditFails = true
	_, err = svc.RecordOfflineTransfer(ctx, req, user.ID)
	require.ErrorContains(t, err, "forced balance update failure")
	require.Equal(t, 115.0, client.User.GetX(ctx, user.ID).Balance)
	require.Equal(t, 1, client.PaymentOrder.Query().CountX(ctx))
	require.Equal(t, 1, client.PaymentAuditLog.Query().CountX(ctx))
}
