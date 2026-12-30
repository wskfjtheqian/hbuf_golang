package hsql

import (
	"context"
	"errors"
	"testing"
)

// 未启用缓存时，写入应执行一次并原样返回执行结果。
func TestClearCacheWithoutCache(t *testing.T) {
	ctx := WithContext(context.Background(), NewDB(), nil)
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"成功", nil},
		{"失败", errors.New("写入失败")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rows, id, err := ClearCache(ctx, "test", "items", func(got context.Context) (int64, int64, error) {
				calls++
				if got != ctx {
					t.Error("写入未收到原始上下文")
				}
				return 2, 17, tc.err
			})
			if calls != 1 {
				t.Fatalf("写入执行了 %d 次，期望 1 次", calls)
			}
			if rows != 2 || id != 17 || err != tc.err {
				t.Fatalf("得到 (%d, %d, %v)，期望 (2, 17, %v)", rows, id, err, tc.err)
			}
		})
	}
}
