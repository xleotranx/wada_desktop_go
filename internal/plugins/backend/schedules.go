package backend

import (
	"context"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/contract/agent"
)

func (p *Plugin) Schedules(ctx context.Context) ([]agent.Schedule, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.Schedules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Schedule, len(list))
	for i, sc := range list {
		out[i] = fromProtoSchedule(sc)
	}
	return out, nil
}

func (p *Plugin) CreateSchedule(ctx context.Context, spec agent.ScheduleSpec) (agent.Schedule, error) {
	h, err := p.current()
	if err != nil {
		return agent.Schedule{}, err
	}
	sc, err := h.CreateSchedule(ctx, toProtoScheduleSpec(spec))
	return fromProtoSchedule(sc), err
}

func (p *Plugin) UpdateSchedule(ctx context.Context, id string, spec agent.ScheduleSpec) (agent.Schedule, error) {
	h, err := p.current()
	if err != nil {
		return agent.Schedule{}, err
	}
	sc, err := h.UpdateSchedule(ctx, id, toProtoScheduleSpec(spec))
	return fromProtoSchedule(sc), err
}

func (p *Plugin) DeleteSchedule(ctx context.Context, id string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.DeleteSchedule(ctx, id)
}

func (p *Plugin) RunSchedule(ctx context.Context, id string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.RunSchedule(ctx, id)
}

func toProtoScheduleSpec(s agent.ScheduleSpec) dto.ScheduleSpec {
	return dto.ScheduleSpec{Name: s.Name, Prompt: s.Prompt, Cron: s.Cron, Every: s.Every, Session: string(s.Session),
		Directory: s.Directory, Workspace: s.Workspace, Profile: s.Profile, Mode: s.Mode, Paused: s.Paused}
}

func fromProtoSchedule(sc dto.Schedule) agent.Schedule {
	s := sc.ScheduleSpec
	var st agent.ScheduleStatus
	switch sc.LastStatus {
	case dto.ScheduleRan:
		st = agent.ScheduleRan
	case dto.ScheduleSkipped:
		st = agent.ScheduleSkipped
	case dto.ScheduleFailed:
		st = agent.ScheduleFailed
	}
	return agent.Schedule{
		ScheduleSpec: agent.ScheduleSpec{Name: s.Name, Prompt: s.Prompt, Cron: s.Cron, Every: s.Every,
			Session: agent.SessionID(s.Session), Directory: s.Directory, Workspace: s.Workspace,
			Profile: s.Profile, Mode: s.Mode, Paused: s.Paused},
		ID: sc.ID, Created: sc.Created, NextRun: sc.NextRun, LastRun: sc.LastRun, LastStatus: st,
		LastError: sc.LastError, LastSession: agent.SessionID(sc.LastSession), Removed: sc.Removed,
	}
}
