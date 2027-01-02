package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestPickRuntimeClaim(t *testing.T) {
	q := []runtimeClaim{{id: 1, ownerID: 1, computer: "user:1"}, {id: 2, ownerID: 1}, {id: 3, ownerID: 2, computer: "user:2"}, {id: 4, ownerID: 3, computer: "team:研发"}}
	for _, c := range []struct {
		name    string
		running []runtimeClaim
		want    int64
	}{
		{"先到先得", nil, 1},
		{"电脑忙就跳过，并优先给没在跑的人", []runtimeClaim{{ownerID: 1, computer: "user:1"}}, 3},
		{"团队电脑被别人占用也跳过", []runtimeClaim{{ownerID: 1}, {ownerID: 2, computer: "user:2"}, {ownerID: 9, computer: "team:研发"}}, 1},
	} {
		if got, ok := pickRuntimeClaim(q, c.running); !ok || got.id != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got.id, c.want)
		}
	}
	if _, ok := pickRuntimeClaim(q[:1], []runtimeClaim{{ownerID: 1, computer: "user:1"}}); ok {
		t.Error("claimed a task whose computer is busy")
	}
}

// 两个实例同时领：每位员工的电脑一次只跑一条，不同员工互不等待，临时任务不受限。
func TestRuntimeClaimParallelPerComputer(t *testing.T) {
	s, dsn := openTokenTestStoreDSN(t)
	ctx := context.Background()
	other, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	bot := int64(7)
	var owners []int64
	for i := range 3 {
		owner := &User{Username: fmt.Sprintf("claim-%d", i)}
		if err := s.CreateUser(ctx, owner); err != nil {
			t.Fatal(err)
		}
		u := owner.ID
		owners = append(owners, u)
		for range 2 {
			if _, err := s.EnqueueRuntimeTask(ctx, RuntimeTask{OwnerID: u, RunAsID: u, BotID: &bot, Prompt: "x", TimeoutSeconds: 30}); err != nil {
				t.Fatal(err)
			}
		}
	}
	claimAll := func() []*RuntimeTask {
		var mu sync.Mutex
		var wg sync.WaitGroup
		var got []*RuntimeTask
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				task, err := []*Store{s, other}[i%2].ClaimRuntimeTask(ctx, 2, time.Minute)
				if errors.Is(err, ErrNotFound) {
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				got = append(got, task)
				mu.Unlock()
			}()
		}
		wg.Wait()
		return got
	}
	for round := range 2 {
		got := claimAll()
		seen := map[int64]bool{}
		for _, task := range got {
			if seen[task.RunAsID] {
				t.Fatalf("round %d: two tasks on one computer", round)
			}
			seen[task.RunAsID] = true
			if err := s.FinishRuntimeTask(ctx, task, RuntimeSucceeded, "ok", "", nil); err != nil {
				t.Fatal(err)
			}
		}
		if len(got) != len(owners) {
			t.Fatalf("round %d: claimed %d tasks, want %d", round, len(got), len(owners))
		}
	}
	for range 2 {
		if _, err := s.EnqueueRuntimeTask(ctx, RuntimeTask{OwnerID: owners[0], RunAsID: owners[0], Prompt: "x", TimeoutSeconds: 30}); err != nil {
			t.Fatal(err)
		}
	}
	if got := claimAll(); len(got) != 2 {
		t.Fatalf("ephemeral tasks claimed %d, want 2", len(got))
	}
}
