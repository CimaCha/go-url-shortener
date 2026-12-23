package service

import (
	"context"

	"github.com/CimaCha/go-url-shortener/internal/model"
)

//go:generate mockgen -source=url_storage.go -destination=mocks/mock_url_storage.gen.go -package=mocks

// URLStorage persists short URLs and their ownership and deletion state.
type URLStorage interface {
	SaveShortURL(ctx context.Context, shortURL, fullURL, userID string) (string, error)
	FindFullURL(ctx context.Context, shortURL string) (string, error)
	SaveShortURLBatch(ctx context.Context, URLRecords []*model.URLRecord, userID string) error
	GetUserURLs(ctx context.Context, userID string) ([]*model.UserRecord, error)
	GetShortURLData(ctx context.Context, shortURL string) (*model.StorageRecord, error)
	DeleteURLsBatch(ctx context.Context, shortURLs []string, userID string) error

	GetInternalStat(ctx context.Context) (*model.InternalStats, error)
}
