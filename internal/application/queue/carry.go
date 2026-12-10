package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
)

func (s *Service) CarrySources(ctx context.Context) ([]domain.Event, error) {
	events, err := s.events.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}

	events = slices.DeleteFunc(
		events, func(e domain.Event) bool {
			return e.Status != domain.StatusClosed
		},
	)

	return events, nil
}

func (s *Service) CarrySource(ctx context.Context, fromID int64) (View, error) {
	event, err := s.events.Get(ctx, fromID)
	if err != nil {
		if errors.Is(err, domain.ErrEventNotFound) {
			return View{}, err
		}

		return View{}, fmt.Errorf("get event: %w", err)
	}

	if event.Status != domain.StatusClosed {
		return View{}, domain.ErrCarrySourceOpen
	}

	return s.view(ctx, event)
}

func (s *Service) CarryTargets(ctx context.Context, fromID int64, fromPos int) ([]domain.Event, error) {
	view, err := s.CarrySource(ctx, fromID)
	if err != nil {
		return nil, fmt.Errorf("get carry source: %w", err)
	}

	hasPosition := slices.ContainsFunc(
		view.Lines, func(line Line) bool {
			return line.Position == fromPos
		},
	)

	if !hasPosition {
		return nil, domain.ErrCarryPosition
	}

	events, err := s.events.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}

	events = slices.DeleteFunc(
		events, func(e domain.Event) bool {
			return e.Status != domain.StatusOpen
		},
	)

	return events, nil
}

func (s *Service) PlanCarry(ctx context.Context, fromID int64, fromPos int, toID int64) (CarryPlan, error) {
	c, err := s.carry(ctx, fromID, fromPos, toID)
	if err != nil {
		return CarryPlan{}, err
	}

	return CarryPlan{
		From:  c.from,
		To:    c.to,
		Lines: s.lines(c.entries, fromPos),
	}, nil
}

func (s *Service) PlanCarryNew(ctx context.Context, fromID int64, fromPos int, title string) (CarryPlan, error) {
	title, err := domain.NormalizeTitle(title)
	if err != nil {
		return CarryPlan{}, err
	}

	source, err := s.CarrySource(ctx, fromID)
	if err != nil {
		return CarryPlan{}, err
	}

	start := slices.IndexFunc(
		source.Lines, func(line Line) bool {
			return line.Position == fromPos
		},
	)
	if start < 0 {
		return CarryPlan{}, domain.ErrCarryPosition
	}

	return CarryPlan{
		From:  source.Event,
		To:    domain.Event{Title: title},
		Lines: source.Lines[start:],
	}, nil
}

func (s *Service) Carry(ctx context.Context, plan CarryPlan, actorID int64) (int, error) {
	if len(plan.Lines) == 0 {
		return 0, domain.ErrCarryPosition
	}

	places := carryPlaceIDs(plan.Lines)

	moved, err := s.entries.Prepend(ctx, plan.From.ID, plan.To.ID, plan.Lines[0].Position, places)
	if err != nil {
		return 0, fmt.Errorf("prepend carry entries: %w", err)
	}

	s.scheduler.Schedule(plan.To.ID)
	s.audit(
		ctx, actorID, ActionEventCarriedOver,
		slog.Int64(AttrFromEventID, plan.From.ID),
		slog.Int64(AttrToEventID, plan.To.ID),
		slog.Int(AttrCount, moved),
	)

	return moved, nil
}

func (s *Service) CreateCarriedEvent(ctx context.Context, plan CarryPlan, actorID int64) error {
	if len(plan.Lines) == 0 {
		return domain.ErrCarryPosition
	}

	target, err := s.targets.Target(ctx)
	if err != nil {
		return fmt.Errorf("get queue target: %w", err)
	}

	event, err := domain.NewEvent(target, plan.To.Title)
	if err != nil {
		return err
	}

	id, entries, err := s.events.CreateWithCarry(
		ctx, event, domain.CarrySelection{
			FromID:  plan.From.ID,
			FromPos: plan.Lines[0].Position,
			Places:  carryPlaceIDs(plan.Lines),
		},
	)
	if err != nil {
		return fmt.Errorf("create queue with carried entries: %w", err)
	}

	event.ID = id

	err = s.publishCreatedEvent(
		ctx, actorID, View{
			Event: event,
			Lines: s.lines(entries, 1),
		},
	)
	if err != nil {
		return err
	}

	s.audit(
		ctx, actorID, ActionEventCarriedOver,
		slog.Int64(AttrFromEventID, plan.From.ID),
		slog.Int64(AttrToEventID, event.ID),
		slog.Int(AttrCount, len(entries)),
	)

	return nil
}

type carryInput struct {
	from    domain.Event
	to      domain.Event
	entries []domain.Entry
}

func (s *Service) carry(ctx context.Context, fromID int64, fromPos int, toID int64) (carryInput, error) {
	from, err := s.events.Get(ctx, fromID)
	if err != nil {
		return carryInput{}, err
	}

	to, err := s.events.Get(ctx, toID)
	if err != nil {
		return carryInput{}, err
	}

	if err := domain.CanCarry(from, to); err != nil {
		return carryInput{}, err
	}

	entries, err := s.entries.List(ctx, fromID)
	if err != nil {
		return carryInput{}, fmt.Errorf("list entries: %w", err)
	}

	places := domain.Places(entries)

	if fromPos < 1 || fromPos > len(places) {
		return carryInput{}, domain.ErrCarryPosition
	}

	return carryInput{
		from:    from,
		to:      to,
		entries: slices.Concat(places[fromPos-1:]...),
	}, nil
}

func carryPlaceIDs(lines []Line) [][]int64 {
	var places [][]int64

	for i, line := range lines {
		if i == 0 || line.Position != lines[i-1].Position {
			places = append(places, nil)
		}

		last := len(places) - 1
		places[last] = append(places[last], line.UserID)
	}

	return places
}
