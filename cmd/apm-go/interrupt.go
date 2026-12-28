package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"charm.land/huh/v2"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

const interruptedExitCode = 130

func init() { deploy.SetBeforeWrite(gitops.BeginWrite) }

func runUntilInterrupted(run func() (*cobra.Command, error)) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer gitops.UseContext(ctx)()
	gitops.OwnChildren()
	defer ux.SetPromptContext(ctx)()
	transport := http.DefaultTransport
	http.DefaultTransport = interruptibleTransport{ctx: ctx, next: transport}
	defer func() { http.DefaultTransport = transport }()

	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupts)

	var cmd *cobra.Command
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		cmd, err = run()
	}()
	interrupted := false
	select {
	case <-interrupts:
		interrupted = true
	case <-done:
		select {
		case <-interrupts:
			interrupted = true
		default:
		}
	}
	if !interrupted {
		if errors.Is(err, huh.ErrUserAborted) {
			return interruptedExitCode
		}
		if err != nil {
			return renderRootError(cmd, err)
		}
		return 0
	}
	go func() {
		<-interrupts
		os.Exit(interruptedExitCode)
	}()
	cancel()
	gitops.StopChildren()
	<-done
	gitops.StopChildren()
	switch {
	case err == nil && gitops.Writing():
		ux.SetConsoleStderr(jsonRequested(cmd))
		ux.Warn(os.Stderr, "Interrupted too late to stop: the command has finished, and nothing is left half done")
	case gitops.Writing() && !errors.Is(err, gitops.ErrInterrupted):
		renderRootError(cmd, err)
	}
	return interruptedExitCode
}

type interruptibleTransport struct {
	ctx  context.Context
	next http.RoundTripper
}

func (t interruptibleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	unlink := context.AfterFunc(t.ctx, cancel)
	stop := func() {
		unlink()
		cancel()
	}
	resp, err := t.next.RoundTrip(req.WithContext(ctx))
	if err != nil {
		stop()
		return nil, err
	}
	resp.Body = interruptibleBody{ReadCloser: resp.Body, stop: stop}
	return resp, nil
}

type interruptibleBody struct {
	io.ReadCloser
	stop func()
}

func (b interruptibleBody) Close() error {
	defer b.stop()
	return b.ReadCloser.Close()
}
