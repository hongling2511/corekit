package main

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
)

// The service layer knows nothing of HTTP or of the database: it takes a
// context.Context and plain structs, and reaches users and secrets through
// userStore and secretStore. Where one call takes several store calls, it
// runs them in one transaction with its transactor; the stores take that
// transaction from the context, and the handlers know nothing of it.

// transactor runs fn in a transaction, which fn's context carries:
// committed when fn returns nil, rolled back when it returns an error or
// panics. db.TxManager is one.
type transactor interface {
	Transaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// maxNameLength is the longest user name, in characters: what the
// users.name column holds.
const maxNameLength = 255

// maxPasswordBytes is the longest password bcrypt takes.
const maxPasswordBytes = 72

// dummyPasswordHash is compared against when a user has no password hash:
// a bcrypt hash, at the default cost, of a password no request is checked
// against with success. A constant, so starting the process hashes nothing.
const dummyPasswordHash = "$2a$10$CXITRhs0u.ZhQE8Zec0Rq.K6B9vr4wWpV1XSLoXbcr0u4coXYfjXu"

// initialSecretName names the secret every new user starts with.
const initialSecretName = "default"

// User is a sample resource.
type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
} //	@name	User

// CreateUser is the input to userService.Create.
type CreateUser struct {
	Name     string
	Password string // optional; a user without one cannot log in
}

// UpdateUser is the input to userService.Update.
type UpdateUser struct {
	Name string
}

type userService struct {
	tx          transactor
	store       userStore
	credentials credentialStore
	secrets     secretStore
}

func newUserService(tx transactor, store userStore, credentials credentialStore, secrets secretStore) *userService {
	return &userService{tx: tx, store: store, credentials: credentials, secrets: secrets}
}

// List returns up to limit users in creation order, after the first offset,
// and how many there are in all.
func (s *userService) List(ctx context.Context, limit, offset int) ([]User, int, error) {
	return s.store.List(ctx, limit, offset)
}

// Get returns the user with id, or ErrUserNotFound.
func (s *userService) Get(ctx context.Context, id string) (User, error) { return s.store.Get(ctx, id) }

// errUserExists is the error of CreateNamed when the name is taken.
var errUserExists = errors.New("a user with this name already exists")

// CreateNamed is Create for a user who must log in and whose name no other
// user has: a name that is taken is errUserExists, and an empty password
// errx.ErrBind. The database does not keep names unique, and Create does
// not check them: two calls at the same moment may both succeed.
func (s *userService) CreateNamed(ctx context.Context, in CreateUser) (User, error) {
	if in.Password == "" {
		return User{}, errx.ErrBind.Wrap(nil, "the password is empty")
	}
	taken, err := s.store.NameTaken(ctx, in.Name)
	if err != nil {
		return User{}, err
	}
	if taken {
		return User{}, fmt.Errorf("%w: %q", errUserExists, in.Name)
	}
	return s.Create(ctx, in)
}

// Create adds a user with its password, kept only as a bcrypt hash, and
// its initial secret, and returns the user with its new ID. All are
// created in one transaction: when any fails, none is kept. An empty or
// too long name, or a too long password, is errx.ErrBind.
func (s *userService) Create(ctx context.Context, in CreateUser) (User, error) {
	if in.Name == "" {
		return User{}, errx.ErrBind.Wrap(nil, "the user name is empty")
	}
	if utf8.RuneCountInString(in.Name) > maxNameLength {
		return User{}, errx.ErrBind.Wrap(nil, fmt.Sprintf("user name longer than %d characters", maxNameLength))
	}
	var hash []byte
	if in.Password != "" {
		if len(in.Password) > maxPasswordBytes {
			return User{}, errx.ErrBind.Wrap(nil, fmt.Sprintf("password longer than %d bytes", maxPasswordBytes))
		}
		var err error
		if hash, err = bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost); err != nil {
			return User{}, fmt.Errorf("hash password: %w", err)
		}
	}
	var created User
	err := s.tx.Transaction(ctx, func(ctx context.Context) error {
		var err error
		if created, err = s.store.Create(ctx, in.Name); err != nil {
			return err
		}
		if hash != nil {
			if err = s.credentials.SetPasswordHash(ctx, created.ID, string(hash)); err != nil {
				return err
			}
		}
		_, err = s.secrets.Create(ctx, created.ID, initialSecretName)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return created, nil
}

// Update renames the user with id and returns it, or ErrUserNotFound.
func (s *userService) Update(ctx context.Context, id string, in UpdateUser) (User, error) {
	u := User{ID: id, Name: in.Name}
	if err := s.store.Update(ctx, u); err != nil {
		return User{}, err
	}
	return u, nil
}

// Delete removes the user with id, and its secrets, or returns ErrUserNotFound.
func (s *userService) Delete(ctx context.Context, id string) error { return s.store.Delete(ctx, id) }

// CheckPassword returns the identity of the user with id when password is
// theirs. An unknown user, one without a password and a wrong password are
// all errx.ErrUnauthenticated, so callers cannot tell which.
func (s *userService) CheckPassword(ctx context.Context, id, password string) (auth.Identity, error) {
	who, _, err := s.Login(ctx, id, password)
	return who, err
}

// Login checks password like CheckPassword and also returns the user's
// credential stamp (see CredentialStamp) as of that check.
func (s *userService) Login(ctx context.Context, id, password string) (auth.Identity, string, error) {
	hash, err := s.credentials.PasswordHash(ctx, id)
	if err != nil && !errors.Is(err, ErrUserNotFound) {
		return auth.Identity{}, "", err
	}
	known := err == nil && hash != ""
	if !known {
		// Compare all the same, so the time taken does not tell which IDs exist.
		hash = dummyPasswordHash
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil || !known {
		// A fixed summary: the ID is the caller's claim, not who they are.
		return auth.Identity{}, "", errx.ErrUnauthenticated.Wrap(nil, "password check failed")
	}
	return auth.Identity{UserID: id}, hash, nil
}

// CredentialStamp returns the credential stamp of the user with id, which
// changes whenever their password does: its bcrypt hash, salted afresh each
// time. A user who no longer exists, or has no password, is
// errx.ErrUnauthenticated. It is an auth.CredentialStamp.
func (s *userService) CredentialStamp(ctx context.Context, id string) (string, error) {
	hash, err := s.credentials.PasswordHash(ctx, id)
	switch {
	case errors.Is(err, ErrUserNotFound):
		return "", errx.ErrUnauthenticated.Wrap(nil, "the user no longer exists")
	case err != nil:
		return "", err
	case hash == "":
		return "", errx.ErrUnauthenticated.Wrap(nil, "the user has no password")
	}
	return hash, nil
}

// Me returns the user the request comes from: the identity in ctx, put
// there by authentication.
func (s *userService) Me(ctx context.Context) (User, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return User{}, errx.ErrUnauthenticated.Wrap(nil, "no identity in the context")
	}
	return s.store.Get(ctx, id.UserID)
}
