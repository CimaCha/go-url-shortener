package grpcserver

import (
	"context"
	"errors"
	"strings"

	shortenerpb "github.com/CimaCha/go-url-shortener/grpc"
	"github.com/CimaCha/go-url-shortener/internal/audit"
	"github.com/CimaCha/go-url-shortener/internal/authentication"
	"github.com/CimaCha/go-url-shortener/internal/service"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type handler struct {
	shortenerpb.UnimplementedShortenerServiceServer
	log     *zap.Logger
	urls    *service.Service
	baseURL string
	audit   audit.Producer
}

// New registers the URL shortener RPCs and their JWT interceptor.
func New(log *zap.Logger, urls *service.Service, baseURL string, builder authentication.TokenBuilder, parser authentication.UserIDParser, producer audit.Producer) *grpc.Server {
	server := grpc.NewServer(grpc.UnaryInterceptor(authentication.GRPCAuth(builder, parser)))
	shortenerpb.RegisterShortenerServiceServer(server, &handler{log: log, urls: urls, baseURL: baseURL, audit: producer})
	return server
}

func (h *handler) ShortenURL(ctx context.Context, req *shortenerpb.URLShortenRequest) (*shortenerpb.URLShortenResponse, error) {
	original := req.GetUrl()
	id, err := h.urls.Shorten(ctx, original, authentication.UserID(ctx))
	if err != nil && !errors.Is(err, service.ErrFullURLExists) {
		return nil, h.rpcError(ctx, err)
	}
	response := shortenerpb.URLShortenResponse_builder{Result: h.baseURL + "/" + id}.Build()
	if errors.Is(err, service.ErrFullURLExists) {
		duplicate := status.New(codes.AlreadyExists, "original URL already exists")
		withDetails, err := duplicate.WithDetails(response)
		if err != nil {
			return nil, duplicate.Err()
		}
		return nil, withDetails.Err()
	}
	h.audit.Record(ctx, h.log, audit.Shorten, original)
	return response, nil
}

func (h *handler) ExpandURL(ctx context.Context, req *shortenerpb.URLExpandRequest) (*shortenerpb.URLExpandResponse, error) {
	original, err := h.urls.Resolve(ctx, req.GetId())
	if err != nil {
		return nil, h.rpcError(ctx, err)
	}
	h.audit.Record(ctx, h.log, audit.Follow, original)
	return shortenerpb.URLExpandResponse_builder{Result: strings.ToValidUTF8(original, "\ufffd")}.Build(), nil
}

func (h *handler) ListUserURLs(ctx context.Context, _ *emptypb.Empty) (*shortenerpb.UserURLsResponse, error) {
	records, err := h.urls.GetUserURLs(ctx, authentication.UserID(ctx))
	if errors.Is(err, service.ErrUserNotFound) {
		return &shortenerpb.UserURLsResponse{}, nil
	}
	if err != nil {
		return nil, h.rpcError(ctx, err)
	}
	urls := make([]*shortenerpb.URLData, len(records))
	for i, record := range records {
		urls[i] = shortenerpb.URLData_builder{
			ShortUrl:    h.baseURL + "/" + record.ShortURL,
			OriginalUrl: strings.ToValidUTF8(record.OriginalURL, "\ufffd"),
		}.Build()
	}
	return shortenerpb.UserURLsResponse_builder{Url: urls}.Build(), nil
}

func (h *handler) rpcError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, service.ErrEmptyURL), errors.Is(err, service.ErrInvalidURL):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, service.ErrURLNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, service.ErrURLHasGone):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		h.log.Error("gRPC shortener operation failed", zap.Error(err))
		return status.Error(codes.Internal, "shortener operation failed")
	}
}
