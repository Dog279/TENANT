package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"tenant/internal/model"
)

const (
	embedWatchTimeout = 30 * time.Second
	embedWatchEvery   = 5 * time.Minute
	embedWatchSlow    = 5 * time.Second
	embedSilentAfter  = 5 * time.Minute
	embedSilentAgain  = 30 * time.Minute
)

type embedWatch struct {
	what  string
	embed func(context.Context) error
	say   func(string)
	now   func() time.Time
	limit time.Duration

	launched bool
	failing  bool
	lastOK   time.Time
	wrote    time.Time
}

func startEmbedWatch(ctx context.Context, router *model.Router, say func(string)) {
	if router == nil {
		return
	}
	emb, prof, err := router.EmbedderForRole(ctx, model.RoleEmbedder)
	if err != nil || prof.Backend == "echo" {
		return
	}
	w := &embedWatch{what: prof.Model + " @ " + prof.Endpoint, say: say, now: time.Now,
		embed: func(ctx context.Context) error {
			v, err := emb.Embed(ctx, []string{"tenant embedder watch"})
			if err == nil && (len(v) != 1 || len(v[0]) == 0) {
				err = errors.New("it returned no vector")
			}
			return err
		}}
	go w.run(ctx)
}

func (w *embedWatch) run(ctx context.Context) {
	w.lastOK = w.now()
	t := time.NewTicker(embedWatchEvery)
	defer t.Stop()
	for {
		w.ask(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *embedWatch) ask(ctx context.Context) {
	limit := w.limit
	if limit == 0 {
		limit = embedWatchTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, limit)
	start := w.now()
	err := w.embed(pctx)
	timedOut := errors.Is(pctx.Err(), context.DeadlineExceeded)
	cancel()
	if ctx.Err() != nil {
		return
	}
	now := w.now()
	if err == nil {
		took := now.Sub(start).Round(10 * time.Millisecond)
		switch {
		case !w.launched && took > embedWatchSlow:
			w.say(fmt.Sprintf("embeddings SLOW: %s answered in %s; memory and wiki search will be slow", w.what, took))
		case !w.launched:
			w.say(fmt.Sprintf("embeddings OK: %s (answered in %s)", w.what, took))
		case w.failing:
			silent := now.Sub(w.lastOK).Round(time.Second)
			w.say(fmt.Sprintf("embeddings answering again: %s (no answer for %s)", w.what, silent))
			if !w.wrote.IsZero() {
				sysEmbedderBack.Log(ctx, "embedder", w.what, "after", silent)
			}
		}
		w.launched, w.failing, w.lastOK, w.wrote = true, false, now, time.Time{}
		return
	}
	why := err.Error()
	if timedOut {
		why = "it took the connection and returned no embedding in " + limit.String()
	}
	if !w.launched {
		w.say(fmt.Sprintf("EMBEDDINGS NOT ANSWERING: %s: %s. Memory and wiki search will fail until it answers; restart the embedding server", w.what, why))
	}
	w.launched, w.failing = true, true
	if silent := now.Sub(w.lastOK); silent >= embedSilentAfter && (w.wrote.IsZero() || now.Sub(w.wrote) >= embedSilentAgain) {
		sysEmbedderSilent.Log(ctx, "embedder", w.what, "for", silent.Round(time.Second), "err", why)
		w.wrote = now
	}
}
