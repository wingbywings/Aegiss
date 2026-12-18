package execution

import (
	"context"
	"io"
	"time"
)

func runDockerStdio[T any](ctx context.Context, image string, exchange func(context.Context, io.Reader, io.Writer) (T, error), options ...string) (T, error) {
	ctx, replies, requests, close := openDockerStdio(ctx, image, 18*time.Second, options...)
	result, err := exchange(ctx, replies, requests)
	if err := close(err); err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

func openDockerStdio(ctx context.Context, image string, timeout time.Duration, options ...string) (context.Context, io.Reader, io.Writer, func(error) error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	stdin, requests := io.Pipe()
	replies, stdout := io.Pipe()
	stop := context.AfterFunc(ctx, func() {
		_ = stdin.CloseWithError(ctx.Err())
		_ = stdout.CloseWithError(ctx.Err())
	})
	done := make(chan error, 1)
	go func() {
		err := runIsolatedDocker(ctx, image, stdin, stdout, options...)
		_ = stdout.CloseWithError(err)
		_ = stdin.CloseWithError(err)
		done <- err
	}()
	return ctx, replies, requests, func(err error) error {
		defer cancel()
		defer stop()
		_ = requests.Close()
		_ = replies.Close()
		if err != nil {
			cancel()
			<-done
			return err
		}
		select {
		case err := <-done:
			return err
		case <-time.After(2 * time.Second):
			cancel()
			<-done
			return context.DeadlineExceeded
		}
	}
}
