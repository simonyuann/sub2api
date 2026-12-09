package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/billingcurrency"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const OfflineTransferPaymentType = "offline_transfer"

type OfflineTransferRequest struct {
	UserID            int64      `json:"user_id"`
	CreditedAmount    float64    `json:"credited_amount"`
	ReceivedAmount    float64    `json:"received_amount"`
	TransferReference string     `json:"transfer_reference"`
	ReceivedAt        *time.Time `json:"received_at"`
	Notes             string     `json:"notes"`
}

func offlineTransferOrderNumber(reference string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(reference)))
	return "OFFLINE-" + hex.EncodeToString(digest[:24])
}

func validOfflineTransferAmount(amount float64) bool {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0.01 || amount > 1_000_000_000 {
		return false
	}
	return amount == math.Round(amount*100)/100
}

// RecordOfflineTransfer applies an already received CNY transfer exactly once.
func (s *PaymentService) RecordOfflineTransfer(ctx context.Context, req OfflineTransferRequest, operatorID int64) (*dbent.PaymentOrder, error) {
	if !billingcurrency.Enabled() {
		return nil, infraerrors.BadRequest("OFFLINE_TRANSFER_CNY_REQUIRED", "offline transfers require a CNY balance ledger")
	}
	if req.UserID <= 0 || operatorID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_OFFLINE_TRANSFER_USER", "a user and an administrator are required")
	}
	if !validOfflineTransferAmount(req.CreditedAmount) || !validOfflineTransferAmount(req.ReceivedAmount) {
		return nil, infraerrors.BadRequest("INVALID_OFFLINE_TRANSFER_AMOUNT", "received and credited amounts must be positive CNY amounts with up to two decimal places")
	}
	req.TransferReference = strings.TrimSpace(req.TransferReference)
	if req.TransferReference == "" || len(req.TransferReference) > 128 || len(req.Notes) > 1000 {
		return nil, infraerrors.BadRequest("INVALID_OFFLINE_TRANSFER_REFERENCE", "enter a transfer reference of up to 128 bytes and notes of up to 1,000 bytes")
	}
	now := time.Now()
	receivedAt := now
	if req.ReceivedAt != nil {
		receivedAt = *req.ReceivedAt
		if receivedAt.IsZero() || receivedAt.After(now) {
			return nil, infraerrors.BadRequest("INVALID_OFFLINE_TRANSFER_TIME", "receipt time must be at or before the current time")
		}
	}

	orderNumber := offlineTransferOrderNumber(req.TransferReference)
	existing, err := s.lookupOfflineTransfer(ctx, orderNumber, req)
	if !dbent.IsNotFound(err) {
		return existing, err
	}
	order, err := s.recordOfflineTransferTx(ctx, req, operatorID, orderNumber, receivedAt, now)
	if dbent.IsConstraintError(err) {
		// A concurrent submission can commit the unique order number first.
		existing, lookupErr := s.lookupOfflineTransfer(ctx, orderNumber, req)
		if !dbent.IsNotFound(lookupErr) {
			return existing, lookupErr
		}
	}
	if err != nil {
		return nil, err
	}
	if s.redeemService != nil {
		s.redeemService.invalidateRedeemCaches(ctx, req.UserID, &RedeemCode{Type: RedeemTypeBalance})
	}
	return order, nil
}

func (s *PaymentService) lookupOfflineTransfer(ctx context.Context, orderNumber string, req OfflineTransferRequest) (*dbent.PaymentOrder, error) {
	order, err := s.entClient.PaymentOrder.Query().Where(paymentorder.OutTradeNoEQ(orderNumber)).Only(ctx)
	if err != nil {
		return nil, err
	}
	if order.PaymentType != OfflineTransferPaymentType || order.UserID != req.UserID ||
		order.Amount != req.CreditedAmount || order.PayAmount != req.ReceivedAmount {
		return nil, infraerrors.Conflict("OFFLINE_TRANSFER_ALREADY_RECORDED", "this transfer reference has already been used for a different recharge")
	}
	return order, nil
}

func (s *PaymentService) recordOfflineTransferTx(ctx context.Context, req OfflineTransferRequest, operatorID int64, orderNumber string, receivedAt, now time.Time) (*dbent.PaymentOrder, error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin offline transfer: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)

	user, err := tx.User.Get(txCtx, req.UserID)
	if dbent.IsNotFound(err) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	code, err := GenerateRedeemCode()
	if err != nil {
		return nil, fmt.Errorf("generate offline transfer balance record: %w", err)
	}
	order, err := tx.PaymentOrder.Create().
		SetUserID(req.UserID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(req.CreditedAmount).
		SetPayAmount(req.ReceivedAmount).
		SetRechargeCode(code).
		SetOutTradeNo(orderNumber).
		SetPaymentType(OfflineTransferPaymentType).
		SetPaymentTradeNo("").
		SetProviderSnapshot(map[string]any{"currency": "CNY"}).
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusCompleted).
		SetPaidAt(receivedAt).
		SetCompletedAt(now).
		SetExpiresAt(now).
		SetClientIP("").
		SetSrcHost("").
		Save(txCtx)
	if err != nil {
		return nil, fmt.Errorf("create offline transfer order: %w", err)
	}
	if err := s.userRepo.UpdateBalance(txCtx, req.UserID, req.CreditedAmount); err != nil {
		return nil, fmt.Errorf("credit offline transfer: %w", err)
	}
	if _, err := tx.RedeemCode.Create().
		SetCode(code).
		SetType(RedeemTypeBalance).
		SetValue(req.CreditedAmount).
		SetStatus(StatusUsed).
		SetUsedBy(req.UserID).
		SetUsedAt(now).
		SetNotes("Offline transfer " + orderNumber).
		Save(txCtx); err != nil {
		return nil, fmt.Errorf("record offline transfer balance history: %w", err)
	}
	detail, err := json.Marshal(map[string]string{
		"transfer_reference": req.TransferReference,
		"notes":              strings.TrimSpace(req.Notes),
	})
	if err != nil {
		return nil, fmt.Errorf("encode offline transfer audit: %w", err)
	}
	if _, err := tx.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(order.ID, 10)).
		SetAction("OFFLINE_TRANSFER_RECORDED").
		SetOperator(strconv.FormatInt(operatorID, 10)).
		SetDetail(string(detail)).
		Save(txCtx); err != nil {
		return nil, fmt.Errorf("audit offline transfer: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit offline transfer: %w", err)
	}
	return order, nil
}
