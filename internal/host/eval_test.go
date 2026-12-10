package host

import (
	"context"
	"testing"
)

func TestEvalExpr(t *testing.T) {
	cases := []struct{ expr, want string }{
		{"12+34", "46"},
		{"2+3*7", "23"},
		{"100/8", "12.5"},
		{"-5+3", "-2"},
		{"1.5*4", "6"},
		{"10-2-3", "5"},
	}
	for _, c := range cases {
		got, err := evalExpr(c.expr)
		if err != nil {
			t.Fatalf("eval %q: %v", c.expr, err)
		}
		if got != c.want {
			t.Fatalf("eval %q = %q, want %q", c.expr, got, c.want)
		}
	}

	// 除零要报错而不是返回 NaN
	if _, err := evalExpr("1/0"); err == nil {
		t.Fatal("1/0 应该报错")
	}
}

func TestClickByStaleIndex(t *testing.T) {
	m := NewMock()
	ctx := context.Background()

	first, err := m.Observe(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.Observe(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	// 拿第一次观察的序号去点：必须被拒绝
	if err := m.Click(ctx, Target{Seq: first.Seq, Index: 4}); err == nil {
		t.Fatal("过期观察序号应该返回 STALE_OBSERVATION")
	}
	// 用最新序号就正常
	if err := m.Click(ctx, Target{Seq: second.Seq, Index: 4}); err != nil {
		t.Fatalf("点击应成功: %v", err)
	}
}
