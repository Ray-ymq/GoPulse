package account

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestOAuthStateEncryptedAndSingleUse(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = client.Close() }()
	manager, err := NewOAuthManager(client, []byte(strings.Repeat("s", 32)), time.Minute, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.CreateState(context.Background(), OAuthState{Provider: "github", Mode: "login", PKCEVerifier: "verifier"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range server.Keys() {
		value, _ := server.Get(key)
		if strings.Contains(value, "verifier") {
			t.Fatal("OAuth 状态不得明文保存 PKCE verifier")
		}
	}
	got, err := manager.ConsumeState(context.Background(), state)
	if err != nil || got.PKCEVerifier != "verifier" {
		t.Fatalf("读取状态失败: %+v %v", got, err)
	}
	if _, err := manager.ConsumeState(context.Background(), state); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("状态应单次使用: %v", err)
	}
}

func TestOAuthExchangeSingleUse(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = client.Close() }()
	manager, _ := NewOAuthManager(client, []byte(strings.Repeat("s", 32)), time.Minute, time.Minute)
	code, err := manager.CreateExchange(context.Background(), OAuthExchange{
		UserID: 9, AuthVersion: 2, Provider: "google", CookieHash: sha256Hex("browser-secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range []string{"", "another-browser"} {
		if _, err := manager.ConsumeExchange(context.Background(), code, cookie); !errors.Is(err, ErrOAuthExchange) {
			t.Fatalf("其他浏览器不得兑换: %v", err)
		}
	}
	got, err := manager.ConsumeExchange(context.Background(), code, "browser-secret")
	if err != nil || got.UserID != 9 || got.AuthVersion != 2 {
		t.Fatalf("兑换失败: %+v %v", got, err)
	}
	if _, err := manager.ConsumeExchange(context.Background(), code, "browser-secret"); !errors.Is(err, ErrOAuthExchange) {
		t.Fatalf("兑换码应单次使用: %v", err)
	}
}

func TestPKCEChallenge(t *testing.T) {
	if got := PKCEChallenge("abc"); got != "ungWv48Bz-pBQUDeXa4iI7ADYaOWF3qctBD_YfIAFa0" {
		t.Fatalf("PKCE challenge = %q", got)
	}
}
