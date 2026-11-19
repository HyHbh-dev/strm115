package tgbot

import "testing"

// Cookie 判定错了的后果很具体：判成「不是 Cookie」就会去发二维码，
// 用户以为命令没生效；判成「是 Cookie」但其实是片名，就会拿片名去登录。
func TestLooksLikeCookie(t *testing.T) {
	yes := []string{
		"_UP_A4A_11_=wba33176c71948bf1a; _UP_D_=pc; __kp=e9af4430-dc09-11f1",
		"__pus=cccb9d5b7eb477dc68a8c09fc8065626AAQbQoztP/ECJBlQt37wNEUZSAqAFMIo1g8",
		"__puus=73ce00c88122cc9fe6f337938424e4f1AARkEIPAb6B2iEL39OU4UwoeD85aMH3HD9U7cBeDk5ibMtTq1Qs2VEYhvCyOXwMLzKBB5hKLY3zg5eyfHwnJyYb9MQ9EPVsP5U11HoOuMNo4vxjDclsGDHcng4q6U9gYaPtUj4jsxCQBobiFDqprz",
	}
	for _, s := range yes {
		if !looksLikeCookie(s) {
			t.Errorf("应判为 Cookie：%.40s…", s)
		}
	}

	no := []string{
		"",
		"115",
		"夸克",
		"沙丘2",
		"tb3711609_2011",
		"__pus", // 只有键名没值
	}
	for _, s := range no {
		if looksLikeCookie(s) {
			t.Errorf("不该判为 Cookie：%q", s)
		}
	}
}
