package vault

import (
	"context"
	"errors"
	"time"
)

// Watch the database for its entire lifetime, including when the bot is
// disabled or blocked on network I/O. Sweep immediately after a restart.
func (s *service) watchArchiveDeliveries(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := s.expireArchiveDeliveries(ctx); err != nil && ctx.Err() == nil {
				s.eventsLog.limited("database_error", "")
			}
			wait(ctx, time.Second)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s *service) expireArchiveDeliveries(ctx context.Context) error {
	rows, err := s.q.QueryContext(ctx, `SELECT r.id,a.id FROM archive_requests a
		JOIN archive_runs r ON r.target=a.target AND r.finished=0
		WHERE a.state IN ('awaiting_web','awaiting_telegram') AND a.delivery_by_ms<=?`, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	// Release the single SQLite connection before starting any writes.
	type expired struct{ run, grant string }
	var pending []expired
	for rows.Next() {
		var item expired
		if err = rows.Scan(&item.run, &item.grant); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, item := range pending {
		// A delivery, manual undo or reapproval can win between the scan
		// and the write. Recheck the exact grant and deadline in the transaction.
		if err := s.holdArchiveRun(ctx, item.run, item.grant, true); err != nil && !errors.Is(err, errConflict) {
			return err
		}
	}
	return nil
}
