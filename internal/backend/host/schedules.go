package host

import (
	"context"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/schedules"
)

// scheduleRunner is the backend as the schedules' runs see it.
type scheduleRunner struct{ h *Backend }

func (r scheduleRunner) Create(ctx context.Context, req dto.CreateSessionRequest) (dto.Session, error) {
	return r.h.Create(ctx, req)
}

func (r scheduleRunner) Send(ctx context.Context, req dto.SendRequest) (dto.SendDisposition, error) {
	return r.h.Send(ctx, req)
}

func (r scheduleRunner) Running(session string) bool { return r.h.turnRunning(session) }

// Schedules is every schedule, by name.
func (h *Backend) Schedules(ctx context.Context) ([]dto.Schedule, error) {
	return h.schedules.List(), nil
}

// CreateSchedule validates and adds a schedule.
func (h *Backend) CreateSchedule(ctx context.Context, spec dto.ScheduleSpec) (dto.Schedule, error) {
	if _, err := schedules.Validate(spec); err != nil {
		return dto.Schedule{}, err
	}
	return h.schedules.Create(ctx, spec)
}

// UpdateSchedule validates and replaces a schedule's spec.
func (h *Backend) UpdateSchedule(ctx context.Context, id string, spec dto.ScheduleSpec) (dto.Schedule, error) {
	if _, err := schedules.Validate(spec); err != nil {
		return dto.Schedule{}, err
	}
	return h.schedules.Update(ctx, id, spec)
}

// DeleteSchedule removes a schedule.
func (h *Backend) DeleteSchedule(ctx context.Context, id string) error {
	return h.schedules.Delete(ctx, id)
}

// RunSchedule runs a schedule at once.
func (h *Backend) RunSchedule(ctx context.Context, id string) error {
	return h.schedules.RunNow(id)
}
