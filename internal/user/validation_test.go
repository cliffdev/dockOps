package user

import (
	"strings"
	"testing"
)

// L10：bcrypt 只取前 72 字节，超长密码会被静默截断；必须在入口拒绝。
func TestValidatePasswordRejectsTooLong(t *testing.T) {
	long := "Aa1" + strings.Repeat("x", 80)
	if err := ValidatePassword(long); err == nil {
		t.Fatal("超过 72 字节的密码应被拒绝")
	}
	// 72 字节以内仍可接受。
	ok := "Aa1" + strings.Repeat("x", 69) // 72 bytes
	if err := ValidatePassword(ok); err != nil {
		t.Fatalf("72 字节密码不应被拒绝: %v", err)
	}
}

// 多字节字符按字节数计算：24 个汉字 = 72 字节，超出即拒绝。
func TestValidatePasswordCountsBytes(t *testing.T) {
	pw := "Aa1" + strings.Repeat("密", 30) // > 72 bytes
	if err := ValidatePassword(pw); err == nil {
		t.Fatal("多字节超长密码应被拒绝")
	}
}

// 邮箱与姓名的基础校验（L10）。
func TestValidateUserProfile(t *testing.T) {
	cases := []struct {
		name  string
		email string
		uname string
		ok    bool
	}{
		{"正常", "ops@example.com", "运维小李", true},
		{"邮箱缺 @", "ops.example.com", "运维", false},
		{"邮箱缺域名点", "ops@example", "运维", false},
		{"邮箱超长", strings.Repeat("a", 250) + "@example.com", "运维", false},
		{"姓名为空", "ops@example.com", "   ", false},
		{"姓名过长", "ops@example.com", strings.Repeat("名", 65), false},
	}
	for _, c := range cases {
		err := ValidateUserProfile(c.email, c.uname)
		if c.ok && err != nil {
			t.Errorf("%s: 期望通过，实际 %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: 期望拒绝，实际通过", c.name)
		}
	}
}
