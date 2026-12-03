package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const controllerLockKey = 0x6563_7331

type Leadership struct {
	conn *pgxpool.Conn
}

func (s *Store) AcquireLeadership(ctx context.Context, key int64) (*Leadership, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire conn: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&ok); err != nil {
		conn.Release()
		return nil, fmt.Errorf("try advisory lock: %w", err)
	}
	if !ok {
		conn.Release()
		return nil, nil
	}
	return &Leadership{conn: conn}, nil
}

func (s *Store) AcquireControllerLeadership(ctx context.Context) (*Leadership, error) {
	return s.AcquireLeadership(ctx, controllerLockKey)
}

func (l *Leadership) Release(ctx context.Context) {
	if l == nil || l.conn == nil {
		return
	}
	l.conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, controllerLockKey)
	l.conn.Release()
	l.conn = nil
}

func (l *Leadership) Alive(ctx context.Context) bool {
	if l == nil || l.conn == nil {
		return false
	}
	return l.conn.Ping(ctx) == nil
}

func (s *Store) WaitForLeadership(ctx context.Context, poll time.Duration) (*Leadership, error) {
	for {
		lease, err := s.AcquireControllerLeadership(ctx)
		if err != nil {
			return nil, err
		}
		if lease != nil {
			return lease, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
	}
}

func (s *Store) Notify(ctx context.Context, channel string) error {
	_, err := s.pool.Exec(ctx, `SELECT pg_notify($1, '')`, channel)
	return err
}

func (s *Store) Listen(ctx context.Context, channel string, onNotify func()) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire conn: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN "+quoteIdent(channel)); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	for {
		if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
			return err
		}
		onNotify()
	}
}

func quoteIdent(s string) string {
	out := make([]byte, 0, len(s)+2)
	out = append(out, '"')
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			out = append(out, '"')
		}
		out = append(out, s[i])
	}
	return string(append(out, '"'))
}
