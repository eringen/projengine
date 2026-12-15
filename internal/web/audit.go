package web

import (
	"context"
	"log"
	"time"

	"github.com/eringen/projengine/internal/auth"
	"github.com/labstack/echo/v4"
)

func audit(c echo.Context, s *auth.Store, event auth.Event) error {
	// A disconnected client should not suppress the audit for a completed write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request().Context()), 2*time.Second)
	defer cancel()
	err := s.Record(ctx, event)
	if err != nil {
		log.Print("could not record workspace activity")
	}
	return err
}
