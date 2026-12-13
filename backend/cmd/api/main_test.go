package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"
)

func TestRunShutdown_StrictStageOrderingAndBudgets(t *testing.T) {
	var order []string
	var budgets []time.Duration

	recordStage := func(name string, ctx context.Context) {
		order = append(order, name)
		if dl, ok := ctx.Deadline(); ok {
			budgets = append(budgets, time.Until(dl))
		}
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	runShutdown(logger, shutdownHooks{
		shutdownHTTP: func(ctx context.Context) error {
			recordStage("http", ctx)
			return nil
		},
		stopWorkers: func(ctx context.Context) error {
			recordStage("workers", ctx)
			return nil
		},
		drainClicks: func(ctx context.Context) error {
			recordStage("clicks", ctx)
			return nil
		},
		closeRedis: func() error {
			order = append(order, "redis")
			return nil
		},
		closeDB: func() {
			order = append(order, "db")
		},
	})

	wantOrder := []string{"http", "workers", "clicks", "redis", "db"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("expected shutdown order %v, got %v", wantOrder, order)
	}

	if len(budgets) != 3 {
		t.Fatalf("expected 3 timed stages, got %d", len(budgets))
	}
	wantBudgets := []time.Duration{httpDrainTimeout, workerDrainTimeout, clickDrainTimeout}
	for i, want := range wantBudgets {
		if budgets[i] <= want-time.Second || budgets[i] > want+100*time.Millisecond {
			t.Fatalf("stage %d expected budget ~%v, got %v", i, want, budgets[i])
		}
	}
}

func TestRunShutdown_ContinuesAllStagesOnErrors(t *testing.T) {
	var order []string
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	runShutdown(logger, shutdownHooks{
		shutdownHTTP: func(context.Context) error {
			order = append(order, "http")
			return errors.New("http timeout")
		},
		stopWorkers: func(context.Context) error {
			order = append(order, "workers")
			return errors.New("worker timeout")
		},
		drainClicks: func(context.Context) error {
			order = append(order, "clicks")
			return errors.New("drain timeout")
		},
		closeRedis: func() error {
			order = append(order, "redis")
			return errors.New("redis close err")
		},
		closeDB: func() {
			order = append(order, "db")
		},
	})

	wantOrder := []string{"http", "workers", "clicks", "redis", "db"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("expected all stages to run despite errors: want %v, got %v", wantOrder, order)
	}
}
