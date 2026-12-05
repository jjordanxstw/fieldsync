package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/domain"
)

// adminStore is what the admin commands need. *store.Store implements it.
type adminStore interface {
	CreateClinic(ctx context.Context, id, name string) error
	CreateEnrollmentCode(ctx context.Context, clinicID string, codeHash []byte, uses int, expiresAt time.Time) error
	RevokeDevice(ctx context.Context, deviceID string) error
}

const usage = `Usage:
  fieldsync-server [serve]                          run the sync API
  fieldsync-server clinic create --name NAME        add a clinic; prints its ID
  fieldsync-server enrollment create --clinic ID [--uses N] [--ttl DURATION]
                                                    create an enrollment code; prints it
  fieldsync-server device revoke DEVICE_ID          stop a device from getting tokens

Configuration comes from FIELDSYNC_* environment variables (see README.md).`

// errUsage means the command line was wrong; the usage has been printed.
var errUsage = errors.New("invalid command line")

// isAdminCommand reports whether args name an admin command.
func isAdminCommand(args []string) bool {
	return len(args) > 0 && (args[0] == "clinic" || args[0] == "enrollment" || args[0] == "device")
}

// runAdmin runs an admin command. Results go to stdout, one per line, so
// scripts can capture them; explanations go to stderr.
func runAdmin(ctx context.Context, s adminStore, args []string, stdout, stderr io.Writer, now func() time.Time) error {
	fail := func(format string, a ...any) error {
		_, _ = fmt.Fprintf(stderr, format+"\n\n%s\n", append(a, usage)...)
		return errUsage
	}
	if len(args) < 2 {
		return fail("missing subcommand")
	}
	flags := flag.NewFlagSet(args[0]+" "+args[1], flag.ContinueOnError)
	flags.SetOutput(stderr)

	switch args[0] + " " + args[1] {
	case "clinic create":
		name := flags.String("name", "", "clinic name")
		if err := flags.Parse(args[2:]); err != nil {
			return errUsage
		}
		if *name == "" {
			return fail("--name is required")
		}
		id := newUUID()
		if err := s.CreateClinic(ctx, id, *name); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, id)
		_, _ = fmt.Fprintf(stderr, "created clinic %q\n", *name)
	case "enrollment create":
		clinic := flags.String("clinic", "", "clinic ID")
		uses := flags.Int("uses", 1, "how many devices may enroll with the code")
		ttl := flags.Duration("ttl", 24*time.Hour, "how long the code is valid")
		if err := flags.Parse(args[2:]); err != nil {
			return errUsage
		}
		switch {
		case !domain.ValidUUID(*clinic):
			return fail("--clinic must be a clinic ID (a lower-case UUID)")
		case *uses < 1:
			return fail("--uses must be at least 1")
		case *ttl <= 0:
			return fail("--ttl must be positive")
		}
		code := auth.NewEnrollmentCode()
		normalized, _ := auth.NormalizeEnrollmentCode(code)
		expires := now().Add(*ttl)
		if err := s.CreateEnrollmentCode(ctx, *clinic, auth.Hash(normalized), *uses, expires); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, code)
		_, _ = fmt.Fprintf(stderr, "valid for %d device(s) until %s; it is not shown again\n", *uses, expires.UTC().Format(time.RFC3339))
	case "device revoke":
		if err := flags.Parse(args[2:]); err != nil {
			return errUsage
		}
		if flags.NArg() != 1 || !domain.ValidUUID(flags.Arg(0)) {
			return fail("device revoke takes one device ID")
		}
		if err := s.RevokeDevice(ctx, flags.Arg(0)); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stderr, "revoked device %s; its current token expires within the token lifetime\n", flags.Arg(0))
	default:
		return fail("unknown command %q", args[0]+" "+args[1])
	}
	return nil
}

// newUUID returns a random version 4 UUID in lower-case canonical form.
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
