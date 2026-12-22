package workspace

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	taskTurnQueueNotificationChannel   = "tugantry_task_turn_queue"
	sharedRunCancelNotificationChannel = "tugantry_shared_run_cancel"
)

type taskTurnQueueEventHub struct {
	mu          sync.Mutex
	nextID      uint64
	subscribers map[string]map[uint64]chan struct{}
	done        chan struct{}
	closed      bool
}

func newTaskTurnQueueEventHub() *taskTurnQueueEventHub {
	return &taskTurnQueueEventHub{subscribers: make(map[string]map[uint64]chan struct{}), done: make(chan struct{})}
}

func (h *taskTurnQueueEventHub) subscribe(ctx context.Context, taskID string) <-chan struct{} {
	updates := make(chan struct{}, 1)
	h.mu.Lock()
	if h.closed {
		close(updates)
		h.mu.Unlock()
		return updates
	}
	h.nextID++
	id := h.nextID
	if h.subscribers[taskID] == nil {
		h.subscribers[taskID] = make(map[uint64]chan struct{})
	}
	h.subscribers[taskID][id] = updates
	h.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
		case <-h.done:
		}
		h.mu.Lock()
		if subscribers := h.subscribers[taskID]; subscribers != nil {
			if existing, ok := subscribers[id]; ok {
				delete(subscribers, id)
				close(existing)
			}
			if len(subscribers) == 0 {
				delete(h.subscribers, taskID)
			}
		}
		h.mu.Unlock()
	}()
	return updates
}

func (h *taskTurnQueueEventHub) publish(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, updates := range h.subscribers[taskID] {
		select {
		case updates <- struct{}{}:
		default:
			// A pending signal already tells the subscriber to read the latest
			// database snapshot. Coalescing avoids unbounded event backlogs.
		}
	}
}

func (h *taskTurnQueueEventHub) publishPrefix(prefix string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, subscribers := range h.subscribers {
		if key != prefix && !strings.HasPrefix(key, prefix+"/") {
			continue
		}
		for _, updates := range subscribers {
			select {
			case updates <- struct{}{}:
			default:
			}
		}
	}
}

func (h *taskTurnQueueEventHub) publishAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subscribers := range h.subscribers {
		for _, updates := range subscribers {
			select {
			case updates <- struct{}{}:
			default:
			}
		}
	}
}

func (h *taskTurnQueueEventHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	close(h.done)
	for taskID, subscribers := range h.subscribers {
		for id, updates := range subscribers {
			delete(subscribers, id)
			close(updates)
		}
		delete(h.subscribers, taskID)
	}
}

// WatchTaskTurnQueue subscribes to committed queue changes for one task. The
// caller must read an initial snapshot after subscribing; this makes changes
// concurrent with the initial read harmless and avoids database polling.
func (s *Store) WatchTaskTurnQueue(ctx context.Context, taskID string) <-chan struct{} {
	return s.queueEvents.subscribe(ctx, taskID)
}

// WatchSharedRunCancel subscribes to cancellation signals for a shared run key
// (matching exact runKey or prefix cancellations). Callers should still keep a
// coarse fallback check for resilience against missed notifications.
func (s *Store) WatchSharedRunCancel(ctx context.Context, runKey string) <-chan struct{} {
	if s.sharedCancelEvents == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return s.sharedCancelEvents.subscribe(ctx, runKey)
}

func (s *Store) notifySharedRunCancel(runKey string) {
	if s.db.dialect == dialectSQLite && s.sharedCancelEvents != nil {
		s.sharedCancelEvents.publishPrefix(runKey)
	}
}

func (s *Store) notifyTaskTurnQueue(taskID string) {
	if s.db.dialect == dialectSQLite {
		s.queueEvents.publish(taskID)
	}
}

func (s *Store) listenTaskTurnQueueEvents(ctx context.Context, conn *pgx.Conn) {
	defer close(s.queueListenerDone)
	reconnects := 0
	for {
		if conn == nil {
			delay := min(30*time.Second, time.Second*time.Duration(1<<min(reconnects, 5)))
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			var err error
			conn, err = connectTaskTurnQueueListener(ctx, s.queueListenerDSN)
			if err != nil {
				reconnects++
				continue
			}
			reconnects = 0
			// Notifications may have been missed while reconnecting. One
			// authoritative snapshot per active subscriber closes that gap.
			s.queueEvents.publishAll()
			if s.sharedCancelEvents != nil {
				s.sharedCancelEvents.publishAll()
			}
		}
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			_ = conn.Close(context.Background())
			conn = nil
			if ctx.Err() != nil {
				return
			}
			continue
		}
		switch notification.Channel {
		case taskTurnQueueNotificationChannel:
			if notification.Payload != "" {
				s.queueEvents.publish(notification.Payload)
			}
		case sharedRunCancelNotificationChannel:
			if notification.Payload != "" && s.sharedCancelEvents != nil {
				s.sharedCancelEvents.publishPrefix(notification.Payload)
			}
		}
	}
}

func connectTaskTurnQueueListener(ctx context.Context, dataSource string) (*pgx.Conn, error) {
	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(connectCtx, dataSource)
	if err != nil {
		return nil, err
	}
	if _, err = conn.Exec(connectCtx, `LISTEN tugantry_task_turn_queue`); err != nil {
		_ = conn.Close(context.Background())
		return nil, err
	}
	if _, err = conn.Exec(connectCtx, `LISTEN tugantry_shared_run_cancel`); err != nil {
		_ = conn.Close(context.Background())
		return nil, err
	}
	return conn, nil
}

func taskTurnQueueNotificationSchema() []string {
	return []string{
		`CREATE OR REPLACE FUNCTION tugantry_notify_task_turn_queue() RETURNS trigger AS $$
		BEGIN
			IF TG_OP = 'DELETE' THEN
				PERFORM pg_notify('tugantry_task_turn_queue', OLD.task_id);
				RETURN OLD;
			END IF;
			PERFORM pg_notify('tugantry_task_turn_queue', NEW.task_id);
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`,
		`DROP TRIGGER IF EXISTS task_turn_queue_notify ON task_turn_queue`,
		`CREATE TRIGGER task_turn_queue_notify AFTER INSERT OR DELETE OR UPDATE OF status,sort_key,started_at,finished_at ON task_turn_queue FOR EACH ROW EXECUTE FUNCTION tugantry_notify_task_turn_queue()`,
	}
}

func sharedRunCancelNotificationSchema() []string {
	return []string{
		`CREATE OR REPLACE FUNCTION tugantry_notify_shared_run_cancel() RETURNS trigger AS $$
		BEGIN
			IF NEW.cancel_requested = 1 THEN
				PERFORM pg_notify('tugantry_shared_run_cancel', NEW.run_key);
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`,
		`DROP TRIGGER IF EXISTS shared_run_cancel_notify ON shared_run_cancellations`,
		`CREATE TRIGGER shared_run_cancel_notify AFTER UPDATE OF cancel_requested ON shared_run_cancellations FOR EACH ROW WHEN (NEW.cancel_requested = 1) EXECUTE FUNCTION tugantry_notify_shared_run_cancel()`,
	}
}
