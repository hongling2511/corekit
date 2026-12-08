package main

import (
	"context"

	samplev1 "github.com/hongling2511/corekit/cmd/sample/gen/sample/v1"
)

// userGRPC adapts gRPC to the user service, as userHandler adapts HTTP.
type userGRPC struct {
	samplev1.UnimplementedUserServiceServer
	svc *userService
}

func (g *userGRPC) GetUser(ctx context.Context, req *samplev1.GetUserRequest) (*samplev1.GetUserResponse, error) {
	user, err := g.svc.Get(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	return &samplev1.GetUserResponse{User: &samplev1.User{Id: user.ID, Name: user.Name}}, nil
}
