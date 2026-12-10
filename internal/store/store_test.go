package store

import (
	"os"
	"strings"
	"testing"

	"denia/internal/llm"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	msgs := []llm.Message{
		{Role: llm.RoleSystem, Content: "sys"},
		{Role: llm.RoleUser, Content: "帮我算 12+34"},
		{Role: llm.RoleAssistant, Content: "12+34 = 46"},
	}
	if err := s.Save("s1", msgs); err != nil {
		t.Fatal(err)
	}

	got, err := s.Load("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[1].Content != "帮我算 12+34" {
		t.Fatalf("往返不一致: %+v", got)
	}

	list, err := s.List()
	if err != nil || len(list) != 1 || list[0] != "s1" {
		t.Fatalf("list 异常: %v %v", list, err)
	}

	// 会话 id 里的路径穿越字符要被清洗，绝不能写到目录外
	if err := s.Save("../../evil", msgs); err != nil {
		t.Fatal(err)
	}
	names, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.ContainsAny(n, "./") {
			t.Fatalf("会话名没有清洗干净: %q", n)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "..") {
			t.Fatalf("不该出现上跳文件: %s", e.Name())
		}
	}
}
