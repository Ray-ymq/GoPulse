package account

import (
	"context"
	"errors"
	"strings"
	"time"

	"gopulse/internal/auth"
	"gopulse/internal/modules/user"
)

// QRCreateData 是创建扫码票据的成功响应。
type QRCreateData struct {
	QRID      string `json:"qr_id"`
	PollToken string `json:"poll_token"`
	QRURL     string `json:"qr_url"`
	ExpiresIn int64  `json:"expires_in"`
}

// CreateQR 创建扫码票据并返回二维码内容。二维码中只包含 qr_id 与扫描凭证。
func (s *Service) CreateQR(ctx context.Context, ip, ua string) (*QRCreateData, error) {
	if s.qr == nil || !s.cfg.Auth.QR.Enabled {
		return nil, ErrProviderDisabled
	}
	ticket, err := s.qr.Create(ctx, maskIP(ip), truncateUA(ua))
	if err != nil {
		return nil, wrapUnavailable(err)
	}
	base := strings.TrimRight(s.cfg.Auth.WebBaseURL, "/")
	url := base + "/qr-login#" + ticket.ID + "." + ticket.ScanToken
	return &QRCreateData{
		QRID:      ticket.ID,
		PollToken: ticket.PollToken,
		QRURL:     url,
		ExpiresIn: int64(ticket.TTL / time.Second),
	}, nil
}

// QRRequester 是扫码确认页展示的发起设备摘要。
type QRRequester struct {
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
}

// QRScanData 是扫码登记成功响应。
type QRScanData struct {
	Status    string      `json:"status"`
	ExpiresIn int64       `json:"expires_in"`
	Requester QRRequester `json:"requester"`
}

// ScanQR 登记扫码用户，只有第一个扫码者成功。
func (s *Service) ScanQR(ctx context.Context, identity auth.Identity, qrID, scanToken string) (*QRScanData, error) {
	if s.qr == nil || !s.cfg.Auth.QR.Enabled {
		return nil, ErrProviderDisabled
	}
	if qrID == "" || scanToken == "" {
		return nil, invalid("二维码参数不能为空")
	}
	ip, ua, remaining, err := s.qr.Scan(ctx, qrID, scanToken, identity.UserID, identity.AuthVersion)
	if err != nil {
		if errors.Is(err, ErrTicketInvalid) || errors.Is(err, ErrTicketConflict) {
			return nil, err
		}
		return nil, wrapUnavailable(err)
	}
	return &QRScanData{
		Status:    "scanned",
		ExpiresIn: int64(remaining / time.Second),
		Requester: QRRequester{IP: ip, UserAgent: ua},
	}, nil
}

// ConfirmQR 确认或拒绝扫码登录。
func (s *Service) ConfirmQR(ctx context.Context, identity auth.Identity, qrID, scanToken, action string) error {
	if s.qr == nil || !s.cfg.Auth.QR.Enabled {
		return ErrProviderDisabled
	}
	if qrID == "" || scanToken == "" {
		return invalid("二维码参数不能为空")
	}
	if err := s.qr.Confirm(ctx, qrID, scanToken, identity.UserID, identity.AuthVersion, action); err != nil {
		if errors.Is(err, ErrTicketInvalid) || errors.Is(err, ErrTicketConflict) {
			return err
		}
		var validation *ValidationError
		if errors.As(err, &validation) {
			return err
		}
		return wrapUnavailable(err)
	}
	return nil
}

// QRPollData 是轮询响应。
type QRPollData struct {
	Status    string       `json:"status"`
	ExpiresIn int64        `json:"expires_in"`
	Login     *LoginResult `json:"login,omitempty"`
}

// PollQR 查询票据状态；确认状态消费票据并为创建页面签发登录态。
func (s *Service) PollQR(ctx context.Context, qrID, pollToken string) (*QRPollData, error) {
	if s.qr == nil || !s.cfg.Auth.QR.Enabled {
		return nil, ErrProviderDisabled
	}
	if qrID == "" || pollToken == "" {
		return nil, invalid("二维码参数不能为空")
	}
	result, err := s.qr.Poll(ctx, qrID, pollToken)
	if err != nil {
		if errors.Is(err, ErrTicketInvalid) {
			return nil, err
		}
		return nil, wrapUnavailable(err)
	}
	data := &QRPollData{Status: result.Status, ExpiresIn: int64(result.ExpiresIn / time.Second)}
	if result.Status != "confirmed" {
		return data, nil
	}
	a, err := s.repo.FindByID(ctx, result.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrTicketInvalid
		}
		return nil, wrapUnavailable(err)
	}
	if a.Status != user.StatusActive || a.AuthVersion != result.AuthVersion {
		return nil, ErrTicketInvalid
	}
	login, err := s.issueLogin(ctx, a)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			return nil, err
		}
		return nil, wrapUnavailable(err)
	}
	data.Login = login
	return data, nil
}

// CancelQR 由创建者取消票据。
func (s *Service) CancelQR(ctx context.Context, qrID, pollToken string) error {
	if s.qr == nil || !s.cfg.Auth.QR.Enabled {
		return ErrProviderDisabled
	}
	if qrID == "" || pollToken == "" {
		return invalid("二维码参数不能为空")
	}
	if err := s.qr.Cancel(ctx, qrID, pollToken); err != nil {
		if errors.Is(err, ErrTicketInvalid) {
			return err
		}
		return wrapUnavailable(err)
	}
	return nil
}

func wrapUnavailable(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return errors.Join(ErrUnavailable, err)
}
