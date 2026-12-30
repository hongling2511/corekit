package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/db"
)

// userPasswordEnv holds the password of the user create-user creates;
// unset or empty, the password is read from standard input. It is not a
// configuration key: `config print` never shows it.
const userPasswordEnv = "SAMPLE_USER_PASSWORD"

// createUserCommand creates one user who can log in, such as the first,
// whom no one is logged in to create through the API. It goes through the
// same service as POST /users, but asks for a password. A name is taken once,
// so running it twice does not make two users.
func createUserCommand(opts *Options) app.Command {
	var name string
	return app.Command{
		Name:  "create-user",
		Short: "Create a user with the password in " + userPasswordEnv + " or on standard input",
		AddFlags: func(fs *pflag.FlagSet) {
			fs.StringVar(&name, "name", "", "name of the user to create")
		},
		Run: func(ctx context.Context) error {
			password, err := readPassword()
			if err != nil {
				return err
			}
			if password == "" {
				return errors.New("the password is empty")
			}
			database, err := db.Open(ctx, &opts.DB, nil)
			if err != nil {
				return err
			}
			tx := db.NewTxManager(database)
			users := newUserDBStore(tx)
			u, err := newUserService(tx, users, users, newSecretDBStore(tx)).Create(ctx, CreateUser{Name: name, Password: password})
			if err == nil {
				// The ID is what the user logs in with.
				slog.InfoContext(ctx, "user created", "id", u.ID, "name", u.Name)
			}
			if cerr := db.Close(context.WithoutCancel(ctx), database); err == nil {
				err = cerr
			}
			return err
		},
	}
}

// readPassword returns the password in userPasswordEnv, else standard
// input without its final line break. It does not prompt on a terminal,
// which would show what is typed.
func readPassword() (string, error) {
	if p := os.Getenv(userPasswordEnv); p != "" {
		return p, nil
	}
	info, err := os.Stdin.Stat()
	if err != nil {
		return "", fmt.Errorf("read the password from standard input: %w", err)
	}
	if info.Mode()&os.ModeCharDevice != 0 { // a terminal, or /dev/null
		return "", errors.New("no password: set " + userPasswordEnv + " or pipe it to standard input")
	}
	// One byte more than a password with a line break may have is enough
	// for the service to refuse a longer one.
	b, err := io.ReadAll(io.LimitReader(os.Stdin, maxPasswordBytes+3))
	if err != nil {
		return "", fmt.Errorf("read the password from standard input: %w", err)
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), nil
}
