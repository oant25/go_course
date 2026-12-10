package trip

import (
	"context"

	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/grpc/trip/addposition"
	"github.com/oant25/go_course/internal/grpc/trip/create"
	"github.com/oant25/go_course/internal/grpc/trip/finish"
	"github.com/oant25/go_course/internal/grpc/trip/get"
	"github.com/oant25/go_course/internal/grpc/trip/listpositions"
)

type Service struct {
	tripv1.UnimplementedTripServiceServer
	create Creator
	get    Getter
	finish Finisher
	add    PositionAdder
	list   PositionLister
}

func New(createTrip Creator, getTrip Getter, finishTrip Finisher, addPosition PositionAdder, listPositions PositionLister) *Service {
	return &Service{create: createTrip, get: getTrip, finish: finishTrip, add: addPosition, list: listPositions}
}

func (s *Service) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return create.Handle(ctx, req, s.create.Execute)
}

func (s *Service) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return get.Handle(ctx, req, s.get.Execute)
}

func (s *Service) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return finish.Handle(ctx, req, s.finish.Execute)
}

func (s *Service) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return addposition.Handle(ctx, req, s.add.Execute)
}

func (s *Service) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return listpositions.Handle(ctx, req, s.list.Execute)
}
