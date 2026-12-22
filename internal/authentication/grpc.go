package authentication

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// GRPCAuth authenticates a JWT or issues one in the response metadata for a new user.
func GRPCAuth(builder TokenBuilder, parser UserIDParser) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		values := metadata.ValueFromIncomingContext(ctx, "authorization")
		var userID string
		switch len(values) {
		case 0:
			id, token, err := issueToken(builder)
			if err != nil {
				return nil, status.Error(codes.Internal, "could not issue token")
			}
			if err := grpc.SetHeader(ctx, metadata.Pairs("authorization", "Bearer "+token)); err != nil {
				return nil, status.Error(codes.Internal, "could not set authorization metadata")
			}
			userID = id
		case 1:
			token := strings.TrimSpace(values[0])
			if scheme, value, ok := strings.Cut(token, " "); ok && strings.EqualFold(scheme, "Bearer") {
				token = strings.TrimSpace(value)
			}
			id, err := parser.GetUserID(token)
			if err != nil {
				return nil, status.Error(codes.Unauthenticated, "invalid authorization token")
			}
			userID = id
		default:
			return nil, status.Error(codes.Unauthenticated, "expected one authorization value")
		}
		return handler(context.WithValue(ctx, contextKey{}, userID), req)
	}
}
