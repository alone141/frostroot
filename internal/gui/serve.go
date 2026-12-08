package gui

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"time"
)

// Stopped is why Serve returned.
type Stopped string

// The reasons a server stops.
const (
	// StoppedQuit is a page's Quit.
	StoppedQuit Stopped = "quit"
	// StoppedIdle is no page, no job and no request for the idle timeout.
	StoppedIdle Stopped = "idle"
	// StoppedWindowClosed is the window the pages were in closed: no page,
	// no job and no request for the window grace, after a page had been
	// there.
	StoppedWindowClosed Stopped = "window-closed"
	// StoppedInterrupted is the context Serve was given ending: Ctrl-C.
	StoppedInterrupted Stopped = "interrupted"
)

// readHeaderTimeout bounds how long a request's headers may take.
const readHeaderTimeout = 10 * time.Second

// shutdownTimeout bounds how long Serve waits for the requests in flight
// once it stops.
const shutdownTimeout = 5 * time.Second

// Serve answers on listener, which listens at 127.0.0.1 on the port the
// server was made for, until a page quits, the server has been idle for the
// idle timeout, the window its pages were in has closed, or ctx ends. A job
// that runs when ctx ends has its context ended too, as one Ctrl-C ends a
// command's, and Serve waits for it to return, so that no mmdebstrap or
// guest outlives the server.
func (s *Server) Serve(ctx context.Context, listener net.Listener) (Stopped, error) {
	address, isTCP := listener.Addr().(*net.TCPAddr)
	if !isTCP || !address.IP.Equal(net.IPv4(127, 0, 0, 1)) || address.Port != s.options.Port {
		return "", errors.New("the server listens only at 127.0.0.1, on the port it was made for")
	}
	server := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ErrorLog:          log.New(s.logger.Writer(), s.logger.Prefix(), 0),
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	stopped, err := s.wait(ctx, served)
	s.jobs.stopAndWait()
	s.stopOnce.Do(func() { close(s.stopping) })
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
		_ = server.Close() // what is still open is let go; the server stops either way
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return stopped, err
}

// wait returns when the server should stop, and why.
func (s *Server) wait(ctx context.Context, served <-chan error) (Stopped, error) {
	for {
		select {
		case <-ctx.Done():
			return StoppedInterrupted, nil
		case <-s.quit:
			return StoppedQuit, nil
		case err := <-served:
			return "", err
		case at := <-s.options.Ticks:
			// At the tick's time: a ticker's tick is at most one interval
			// old, and the check then depends on nothing that moves after.
			idle := s.jobs.idleAt(at)
			if idle >= s.options.IdleTimeout {
				return StoppedIdle, nil
			}
			if idle >= s.options.WindowGrace && s.options.InWindow() && s.jobs.pageEverFollowed() {
				return StoppedWindowClosed, nil
			}
		}
	}
}
