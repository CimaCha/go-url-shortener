package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/CimaCha/go-url-shortener/internal/model"
	"github.com/CimaCha/go-url-shortener/internal/repository"
	"github.com/CimaCha/go-url-shortener/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrPingDataBase indicates that the database did not respond to Ping.
	ErrPingDataBase = errors.New("failed to ping database")
	// ErrCreateNewPool indicates that a PostgreSQL pool could not be created.
	ErrCreateNewPool = errors.New("failed to create new pool")
)

// Storage persists URLs in PostgreSQL through Pool.
type Storage struct {
	Pool *pgxpool.Pool
}

// NewDatabaseStorage opens PostgreSQL, checks connectivity, and applies migrations.
func NewDatabaseStorage(ctx context.Context, databaseURL string) (*Storage, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCreateNewPool, err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	if err = pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("%w: %w", ErrPingDataBase, err)
	}
	if err = migrations.Up(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return &Storage{Pool: pool}, nil
}

// SaveShortURL inserts a mapping and reports short or original URL conflicts.
func (s Storage) SaveShortURL(ctx context.Context, shortURL, fullURL, userID string) (string, error) {
	var storedFullURL string
	err := s.Pool.QueryRow(ctx, "INSERT INTO urls(short_url, full_url, user_id) VALUES ($1,$2, $3) ON CONFLICT (full_url) DO UPDATE SET full_url=urls.full_url RETURNING urls.short_url;", shortURL, fullURL, userID).Scan(&storedFullURL)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return "", repository.ErrShortURLExists
	}
	if err != nil {
		return "", err
	}
	if storedFullURL != shortURL {
		return storedFullURL, repository.ErrFullURLExists
	}

	return "", err
}

// FindFullURL resolves a short ID unless it is absent or deleted.
func (s Storage) FindFullURL(ctx context.Context, shortURL string) (string, error) {
	var fullURL string
	var deleted bool
	err := s.Pool.QueryRow(ctx, "SELECT full_url, COALESCE(deleted_flag, false) FROM urls WHERE short_url = $1", shortURL).Scan(&fullURL, &deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", repository.ErrURLNotFound
	}
	if err != nil {
		return "", err
	}
	if deleted {
		return "", repository.ErrURLHasGone
	}
	return fullURL, nil
}

// Close releases the PostgreSQL connection pool.
func (s Storage) Close() {
	s.Pool.Close()
}

// Ping checks connectivity to PostgreSQL.
func (s Storage) Ping(ctx context.Context) error {
	return s.Pool.Ping(ctx)
}

// SaveShortURLBatch inserts a batch in one transaction.
func (s Storage) SaveShortURLBatch(ctx context.Context, URLRecords []*model.URLRecord, userID string) error {
	// начинаем транзакцию
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}

	defer tx.Rollback(ctx)

	var rows [][]interface{}
	for _, urls := range URLRecords {
		rows = append(rows, []interface{}{urls.ShortURL, urls.OriginalURL, userID})
	}

	_, err = tx.CopyFrom(
		ctx,
		pgx.Identifier{"urls"},
		[]string{"short_url", "full_url", "user_id"},
		pgx.CopyFromRows(rows),
	)

	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			if pgErr.ConstraintName == "urls_pkey" {
				return repository.ErrShortURLExists
			}
			return repository.ErrFullURLExists
		}
		return err
	}

	// завершаем транзакцию
	return tx.Commit(ctx)
}

// GetUserURLs returns the mappings belonging to a user.
func (s Storage) GetUserURLs(ctx context.Context, userID string) ([]*model.UserRecord, error) {
	var userRecords []*model.UserRecord
	rows, err := s.Pool.Query(ctx, "SELECT full_url, short_url FROM urls WHERE user_id = $1", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var userRecord model.UserRecord
		err = rows.Scan(&userRecord.OriginalURL, &userRecord.ShortURL)
		if err != nil {
			return nil, err
		}

		userRecords = append(userRecords, &userRecord)
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	return userRecords, nil
}

// GetShortURLData returns ownership and deletion metadata for a short ID.
func (s Storage) GetShortURLData(ctx context.Context, shortURL string) (*model.StorageRecord, error) {
	data := &model.StorageRecord{}
	err := s.Pool.QueryRow(ctx,
		"SELECT user_id, full_url, COALESCE(deleted_flag, false) FROM urls WHERE short_url = $1",
		shortURL,
	).Scan(&data.UserID, &data.OriginalURL, &data.DeletedFlag)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, repository.ErrURLNotFound
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// DeleteURLsBatch marks the user's matching short IDs as deleted.
func (s Storage) DeleteURLsBatch(ctx context.Context, shortURLs []string, userID string) error {
	_, err := s.Pool.Exec(ctx, "UPDATE urls SET deleted_flag = true WHERE short_url = ANY($1) AND user_id = $2", shortURLs, userID)
	return err
}

func (s Storage) GetInternalStat(ctx context.Context) (*model.InternalStats, error) {
	internalStat := new(model.InternalStats)
	err := s.Pool.QueryRow(ctx, "SELECT COUNT(*), COUNT(DISTINCT user_id) FROM urls").
		Scan(&internalStat.URLs, &internalStat.Users)
	if err != nil {
		return nil, err
	}
	return internalStat, nil
}
