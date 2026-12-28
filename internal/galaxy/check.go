package galaxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"time"
)

// checkTimeout bounds a check, including its second attempt.
const checkTimeout = 20 * time.Second

// noAPIError reports a server without a Galaxy API. It does not unwrap to its
// cause: a wrong source must not look like missing content.
type noAPIError struct {
	source *url.URL
	cause  error
}

func (e *noAPIError) Error() string {
	if e.cause == nil {
		return fmt.Sprintf("no Galaxy API at %s", e.source)
	}
	return fmt.Sprintf("no Galaxy API at %s: %v", e.source, e.cause)
}

// Check tests whether source is a working Galaxy server that offers the given
// API versions, such as "v3".
func Check(ctx context.Context, source string, apis ...string) error {
	c, err := New(source)
	if err != nil {
		return err
	}
	c.attempts = 2
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	for _, api := range apis {
		if _, err := c.root(ctx, api); err != nil {
			return err
		}
	}
	return nil
}

// Reason describes an error of Check without details of the network, such as
// addresses, so that it can be shown to everybody.
func Reason(err error) string {
	var none *noAPIError
	if errors.As(err, &none) {
		if none.cause == nil {
			return "is not a Galaxy server"
		}
		err = none.cause
	} else {
		return "does not offer the API that is needed"
	}
	var status *statusError
	var network net.Error
	switch {
	case errors.As(err, &status):
		return fmt.Sprintf("answers with status %d", status.code)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "does not answer in time"
	case errors.As(err, &network):
		return "cannot be reached"
	}
	return "is not a Galaxy server"
}
