package relation

import (
	"context"
	"errors"
	"testing"

	"gopulse/internal/auth"
)

type unmuteStore struct {
	Store
	unmute func(context.Context, int64, uint64, int64) error
}

func (s unmuteStore) Unmute(ctx context.Context, actorID int64, version uint64, targetID int64) error {
	return s.unmute(ctx, actorID, version, targetID)
}

func TestUnmuteInvalidatesFeedOnlyAfterSuccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"account changed", ErrAccountChanged},
		{"storage unavailable", errors.New("storage unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := &recordingInvalidator{}
			store := unmuteStore{unmute: func(_ context.Context, actorID int64, version uint64, targetID int64) error {
				if actorID != 7 || version != 3 || targetID != 8 {
					t.Fatalf("解除屏蔽参数 = %d/%d/%d, want 7/3/8", actorID, version, targetID)
				}
				return tc.err
			}}
			err := testService(t, store, inv).Unmute(context.Background(), auth.Identity{UserID: 7, AuthVersion: 3}, 8)
			if tc.err != nil {
				if !errors.Is(err, tc.err) || len(inv.ids) != 0 {
					t.Fatalf("解除屏蔽失败时 err=%v, 失效用户=%v", err, inv.ids)
				}
				return
			}
			if err != nil || len(inv.ids) != 1 || inv.ids[0] != 7 {
				t.Fatalf("解除屏蔽成功时 err=%v, 失效用户=%v, want [7]", err, inv.ids)
			}
		})
	}
}
