package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// chatIntentSummaries returns the summaries of the task's intents in creation
// order (oldest first). Each rule-mode "intent X" chat turn injects one intent
// when it actually runs, so this is the order the queued turns drained in.
func chatIntentSummaries(t *testing.T, task *Task) []string {
	t.Helper()
	nodes, err := task.Store.ListAllByKind(db.KindIntent, 100)
	if err != nil {
		t.Fatal(err)
	}
	// ListAllByKind is newest-first by id; reverse to creation order.
	out := make([]string, 0, len(nodes))
	for i := len(nodes) - 1; i >= 0; i-- {
		var p struct {
			Summary string `json:"summary"`
		}
		_ = json.Unmarshal(nodes[i].Payload, &p)
		out = append(out, p.Summary)
	}
	return out
}

// TestChatQueueFIFODrain verifies that human messages sent while the main agent
// is busy are queued (not rejected) and drain in FIFO order once it frees up.
func TestChatQueueFIFODrain(t *testing.T) {
	s, task, _ := bridgeCommandServer(t)

	// Simulate a turn already in flight so new messages must queue.
	s.chatMu.Lock()
	s.chatBusy[task.ID] = true
	s.chatMu.Unlock()

	for _, msg := range []string{"intent A", "intent B", "intent C"} {
		mode, _, err := s.startTaskChat(task, taskChatTurn{Message: msg})
		if err != nil || mode != "queued" {
			t.Fatalf("send %q while busy: mode=%q err=%v (want mode=queued)", msg, mode, err)
		}
	}
	s.chatMu.Lock()
	qlen := len(s.chatQueue[task.ID])
	s.chatMu.Unlock()
	if qlen != 3 {
		t.Fatalf("queue depth before drain = %d, want 3", qlen)
	}

	// Free the task and drain, exactly as finishTaskChat does at turn end.
	s.chatMu.Lock()
	delete(s.chatBusy, task.ID)
	s.chatMu.Unlock()
	s.pumpChatQueue(task.ID)

	// A leftover pump goroutine (one is kicked per enqueue) may do the draining
	// instead of the synchronous call above; wait for the queue to settle.
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.chatMu.Lock()
		qlen = len(s.chatQueue[task.ID])
		busy := s.chatBusy[task.ID]
		pumping := s.chatPumping[task.ID]
		s.chatMu.Unlock()
		if qlen == 0 && !busy && !pumping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue not drained: %d left (busy=%v pumping=%v)", qlen, busy, pumping)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if got := chatIntentSummaries(t, task); len(got) != 3 || got[0] != "A" || got[1] != "B" || got[2] != "C" {
		t.Fatalf("drain order = %v, want [A B C]", got)
	}
}

// TestChatQueueCapRejects verifies the queue is bounded: once it holds
// chatQueueCap turns, a further message is refused with errTaskChatBusy (→ HTTP
// 409) rather than enqueued without bound.
func TestChatQueueCapRejects(t *testing.T) {
	s, task, _ := bridgeCommandServer(t)

	s.chatMu.Lock()
	s.chatBusy[task.ID] = true
	s.chatMu.Unlock()

	for i := 0; i < chatQueueCap; i++ {
		if _, _, err := s.startTaskChat(task, taskChatTurn{Message: "status"}); err != nil {
			t.Fatalf("enqueue %d/%d while busy: %v", i+1, chatQueueCap, err)
		}
	}
	if _, _, err := s.startTaskChat(task, taskChatTurn{Message: "status"}); !errors.Is(err, errTaskChatBusy) {
		t.Fatalf("send past the cap: err = %v, want errTaskChatBusy", err)
	}
	s.chatMu.Lock()
	qlen := len(s.chatQueue[task.ID])
	s.chatMu.Unlock()
	if qlen != chatQueueCap {
		t.Fatalf("queue depth = %d, want %d", qlen, chatQueueCap)
	}
}

// TestChatQueueStopFlushes verifies that an explicit stopChat discards queued
// follow-ups instead of letting them fire after the user stopped.
func TestChatQueueStopFlushes(t *testing.T) {
	s, task, _ := bridgeCommandServer(t)

	s.chatMu.Lock()
	s.chatBusy[task.ID] = true
	s.chatMu.Unlock()

	doneErr := make(chan error, 2)
	for range 2 {
		if _, _, err := s.startTaskChat(task, taskChatTurn{
			Message: "intent X",
			Done:    func(_ string, err error) { doneErr <- err },
		}); err != nil {
			t.Fatalf("enqueue while busy: %v", err)
		}
	}

	// stopChat should drop the two queued turns and fire their Done.
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+task.ID+"/chat/stop", nil)
	req.SetPathValue("id", task.ID)
	rec := httptest.NewRecorder()
	s.stopChat(rec, req)

	s.chatMu.Lock()
	qlen := len(s.chatQueue[task.ID])
	s.chatMu.Unlock()
	if qlen != 0 {
		t.Fatalf("queue after stop = %d, want 0", qlen)
	}
	for range 2 {
		select {
		case err := <-doneErr:
			if err == nil {
				t.Fatal("dropped queued turn reported success")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("dropped queued turn never fired Done")
		}
	}
	// No intents should have been injected: the turns never ran.
	if got := chatIntentSummaries(t, task); len(got) != 0 {
		t.Fatalf("intents after stop = %v, want none", got)
	}
}
