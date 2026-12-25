package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/hongling2511/corekit/cmd/sample/sdk"
	"github.com/hongling2511/corekit/config"
)

// passwordEnv holds the password login and users create take; unset or
// empty, it is read from standard input.
const passwordEnv = envPrefix + "_PASSWORD"

// cli is what the commands share, set before each runs.
type cli struct {
	opts   *options
	path   string // the configuration file
	client *sdk.ClientWithResponses
	json   bool
	out    io.Writer
	errOut io.Writer
}

func newRootCommand() *cobra.Command {
	c := &cli{opts: newOptions()}
	var configFlag, output string
	root := &cobra.Command{
		Use:           "samplectl",
		Short:         "Manage the users and secrets of a sample service",
		SilenceUsage:  true,
		SilenceErrors: true, // main prints the error
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			switch output {
			case "table":
			case "json":
				c.json = true
			default:
				return fmt.Errorf("--output: %q is not table or json", output)
			}
			c.out, c.errOut = cmd.OutOrStdout(), cmd.ErrOrStderr()
			var err error
			if c.path, err = configPath(configFlag); err != nil {
				return err
			}
			if err := c.opts.load(cmd.Context(), c.path, cmd.Flags()); err != nil {
				return err
			}
			var opts []sdk.ClientOption
			if c.opts.Token != "" {
				opts = append(opts, sdk.WithToken(c.opts.Token))
			}
			c.client, err = sdk.New(c.opts.Server, opts...)
			return err
		},
	}
	flags := root.PersistentFlags()
	if err := config.AddFlags(c.opts, flags); err != nil {
		panic(err) // two flags of one name
	}
	flags.StringVarP(&configFlag, "config", "c", "", "configuration file (default "+configEnv+", else samplectl/config.json in the user's configuration directory)")
	flags.StringVarP(&output, "output", "o", "table", "output format: table or json")
	root.AddCommand(c.loginCommand(), c.meCommand(), c.usersCommand(), c.secretsCommand())
	return root
}

func (c *cli) loginCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "login USER_ID",
		Short: "Log in with the password in " + passwordEnv + " or on standard input, and keep the token in the configuration file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			password, err := readPassword(cmd.InOrStdin())
			if err != nil {
				return err
			}
			r, err := c.client.LoginWithResponse(cmd.Context(), sdk.LoginRequest{UserId: args[0], Password: password})
			if err != nil {
				return err
			}
			c.opts.Token = r.JSON200.Data.Token
			if err := c.opts.save(c.path); err != nil {
				return fmt.Errorf("keep the token: %w", err)
			}
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "logged in to %s until %s\n", c.opts.Server, r.JSON200.Data.ExpiresAt.Local().Format("2006-01-02 15:04:05"))
			return err
		},
	}
}

func (c *cli) meCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "me",
		Short: "Show the user logged in",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := c.client.GetMeWithResponse(cmd.Context())
			if err != nil {
				return err
			}
			return c.printUsers(r.JSON200.Data, r.JSON200.Data)
		},
	}
}

func (c *cli) usersCommand() *cobra.Command {
	users := &cobra.Command{Use: "users", Short: "Manage users"}
	var withPassword bool
	create := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a user",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := sdk.CreateUserRequest{Name: args[0]}
			if withPassword {
				password, err := readPassword(cmd.InOrStdin())
				if err != nil {
					return err
				}
				req.Password = &password
			}
			r, err := c.client.CreateUserWithResponse(cmd.Context(), req)
			if err != nil {
				return err
			}
			return c.printUsers(r.JSON200.Data, r.JSON200.Data)
		},
	}
	create.Flags().BoolVar(&withPassword, "with-password", false, "give the user the password in "+passwordEnv+" or on standard input; without one they cannot log in")
	users.AddCommand(
		create,
		listCommand("List the users, a page at a time", func(ctx context.Context, page, size int) error {
			r, err := c.client.ListUsersWithResponse(ctx, &sdk.ListUsersParams{Page: &page, PageSize: &size})
			if err != nil {
				return err
			}
			if err := c.printUsers(r.JSON200.Data.Items, r.JSON200.Data.Items...); err != nil {
				return err
			}
			return c.noteTotal(page, len(r.JSON200.Data.Items), r.JSON200.Data.Total)
		}),
		&cobra.Command{
			Use: "get ID", Short: "Show a user", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := c.client.GetUserWithResponse(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return c.printUsers(r.JSON200.Data, r.JSON200.Data)
			},
		},
		&cobra.Command{
			Use: "update ID NAME", Short: "Rename a user", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := c.client.UpdateUserWithResponse(cmd.Context(), args[0], sdk.UpdateUserRequest{Name: args[1]})
				if err != nil {
					return err
				}
				return c.printUsers(r.JSON200.Data, r.JSON200.Data)
			},
		},
		deleteCommand("a user and their secrets", func(ctx context.Context, id string) error {
			_, err := c.client.DeleteUserWithResponse(ctx, id)
			return err
		}),
	)
	return users
}

func (c *cli) secretsCommand() *cobra.Command {
	secrets := &cobra.Command{Use: "secrets", Short: "Manage secrets"}
	secrets.AddCommand(
		&cobra.Command{
			Use: "create USER_ID NAME", Short: "Create a secret and show its key, this once; the service lets a user logged in create only their own", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := c.client.CreateSecretWithResponse(cmd.Context(), sdk.CreateSecretRequest{UserId: args[0], Name: args[1]})
				if err != nil {
					return err
				}
				return c.printSecrets(r.JSON200.Data, r.JSON200.Data)
			},
		},
		listCommand("List the secrets, a page at a time", func(ctx context.Context, page, size int) error {
			r, err := c.client.ListSecretsWithResponse(ctx, &sdk.ListSecretsParams{Page: &page, PageSize: &size})
			if err != nil {
				return err
			}
			if err := c.printSecrets(r.JSON200.Data.Items, r.JSON200.Data.Items...); err != nil {
				return err
			}
			return c.noteTotal(page, len(r.JSON200.Data.Items), r.JSON200.Data.Total)
		}),
		&cobra.Command{
			Use: "get ID", Short: "Show a secret", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := c.client.GetSecretWithResponse(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return c.printSecrets(r.JSON200.Data, r.JSON200.Data)
			},
		},
		&cobra.Command{
			Use: "update ID NAME", Short: "Rename a secret", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := c.client.RenameSecretWithResponse(cmd.Context(), args[0], sdk.RenameSecretRequest{Name: args[1]})
				if err != nil {
					return err
				}
				return c.printSecrets(r.JSON200.Data, r.JSON200.Data)
			},
		},
		deleteCommand("a secret", func(ctx context.Context, id string) error {
			_, err := c.client.DeleteSecretWithResponse(ctx, id)
			return err
		}),
	)
	return secrets
}

// listCommand returns the command that lists the page its flags name.
func listCommand(short string, list func(ctx context.Context, page, size int) error) *cobra.Command {
	var page, size int
	cmd := &cobra.Command{
		Use: "list", Short: short, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return list(cmd.Context(), page, size) },
	}
	cmd.Flags().IntVar(&page, "page", 1, "page to list, from 1")
	cmd.Flags().IntVar(&size, "page-size", 20, "the most items in a page, up to 100")
	return cmd
}

// noteTotal says on standard error, apart from the data, when a page is
// not the whole list.
func (c *cli) noteTotal(page, shown, total int) error {
	if shown == total {
		return nil
	}
	_, err := fmt.Fprintf(c.errOut, "page %d: %d of %d\n", page, shown, total)
	return err
}

func deleteCommand(what string, remove func(ctx context.Context, id string) error) *cobra.Command {
	return &cobra.Command{
		Use: "delete ID", Short: "Delete " + what, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return remove(cmd.Context(), args[0]) },
	}
}

// printUsers prints users as a table, or v as JSON.
func (c *cli) printUsers(v any, users ...sdk.User) error {
	rows := [][]string{{"ID", "NAME"}}
	for _, u := range users {
		rows = append(rows, []string{u.Id, u.Name})
	}
	return c.print(v, rows)
}

// printSecrets prints secrets as a table, or v as JSON; the key only when
// there is one.
func (c *cli) printSecrets(v any, secrets ...sdk.Secret) error {
	rows := [][]string{{"ID", "USER_ID", "NAME"}}
	for _, s := range secrets {
		row := []string{s.Id, s.UserId, s.Name}
		if s.Key != nil {
			rows[0] = append(rows[0], "KEY")
			row = append(row, *s.Key)
		}
		rows = append(rows, row)
	}
	return c.print(v, rows)
}

func (c *cli) print(v any, rows [][]string) error {
	if c.json {
		enc := json.NewEncoder(c.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	w := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		if _, err := fmt.Fprintln(w, strings.Join(row, "\t")); err != nil {
			return err
		}
	}
	return w.Flush()
}

// readPassword returns the password in passwordEnv, else standard input
// without its final line break. It does not prompt on a terminal, which
// would show what is typed.
func readPassword(in io.Reader) (string, error) {
	if p := os.Getenv(passwordEnv); p != "" {
		return p, nil
	}
	if f, ok := in.(*os.File); ok {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 { // a terminal, or /dev/null
			return "", errors.New("no password: set " + passwordEnv + " or pipe it to standard input")
		}
	}
	b, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return "", fmt.Errorf("read the password from standard input: %w", err)
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), nil
}
