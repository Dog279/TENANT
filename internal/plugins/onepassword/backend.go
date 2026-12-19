package onepassword

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type Vault struct {
	ID   string
	Name string
}

type ItemOverview struct {
	ID        string
	Title     string
	Category  string
	Vault     Vault
	Tags      []string
	UpdatedAt string
}

type Field struct {
	ID        string
	Label     string
	Type      string
	Purpose   string
	Value     string
	Reference string
	Section   string
}

type URL struct {
	Label   string
	Href    string
	Primary bool
}

type Item struct {
	ID        string
	Title     string
	Category  string
	Vault     Vault
	Tags      []string
	Fields    []Field
	URLs      []URL
	UpdatedAt string
}

type FieldInput struct {
	Label     string
	Value     string
	Concealed bool
}

type CreateParams struct {
	Vault            string
	Title            string
	Category         string
	Username         string
	Password         string
	URL              string
	Notes            string
	Tags             []string
	Fields           []FieldInput
	GeneratePassword bool
}

type EditParams struct {
	Vault            string
	Item             string
	Title            string
	URL              string
	Tags             []string
	Fields           []FieldInput
	GeneratePassword bool
}

type Identity struct {
	URL   string
	Email string
	Type  string
	ID    string
}

type Backend interface {
	WhoAmI(ctx context.Context) (Identity, error)
	Vaults(ctx context.Context) ([]Vault, error)
	Items(ctx context.Context, vault string, categories, tags []string) ([]ItemOverview, error)
	Item(ctx context.Context, vault, item string) (Item, error)
	Read(ctx context.Context, reference string) (string, error)
	Create(ctx context.Context, p CreateParams) (Item, error)
	Edit(ctx context.Context, p EditParams) (Item, error)
	Archive(ctx context.Context, vault, item string) error
}

var (
	ErrCLINotFound    = errors.New("the 1Password CLI (op) was not found")
	ErrAuth           = errors.New("1Password refused the sign-in")
	ErrAppUnavailable = errors.New("the 1Password app did not answer the CLI")
	errAppRefused     = fmt.Errorf("%w", ErrAppUnavailable)
	ErrNotApproved    = errors.New("the request was not approved in the 1Password app")
	ErrRateLimited    = errors.New("1Password's rate limit is reached; wait for the window to reset")
	ErrNotFound       = errors.New("not found in 1Password")
)

func Concealed(f Field) bool {
	switch strings.ToUpper(f.Type) {
	case "CONCEALED", "OTP", "SSHKEY", "CREDIT_CARD_NUMBER":
		return true
	}
	return strings.ToUpper(f.Purpose) == "PASSWORD"
}

func ParseReference(ref string) (vault, item, field string, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(ref), "op://")
	if !found {
		return "", "", "", false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}
