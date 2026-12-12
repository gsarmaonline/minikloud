// Package cloud creates the servers of a cluster at a cloud provider. A server
// it creates becomes an ordinary node afterwards: minikloud reaches it over
// SSH with its own key and installs k3s the way it does on any machine.
package cloud

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// Providers minikloud can create servers at.
const (
	Hetzner = "hetzner"
	AWS     = "aws"
)

// Location is a place to create servers in.
type Location struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Size is a kind of server.
type Size struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	CPUs        int     `json:"cpus"`
	MemoryGB    float64 `json:"memory_gb"`
	DiskGB      int     `json:"disk_gb"`
	Arch        string  `json:"arch"`
	// MonthlyEUR is the price per month including tax, or empty when unknown.
	MonthlyEUR string `json:"monthly_eur,omitempty"`
}

// Options is what a provider offers.
type Options struct {
	Locations []Location `json:"locations"`
	Sizes     []Size     `json:"sizes"`
}

// ServerSpec is a server to create.
type ServerSpec struct {
	Name     string
	Size     string
	Location string
	Image    string
	// UserData is the cloud-init document the server boots with.
	UserData string
	// Cluster names the cluster the server is for; the provider labels the
	// server with it, and the firewall selects on it.
	Cluster string
}

// Server is a server at a provider.
type Server struct {
	ID string
	// IP is the public IPv4 address; empty until the server has one.
	IP string
	// Running is true once the provider reports the server as started.
	Running bool
	// Size and Location are what the provider says the server is; empty when
	// it does not say.
	Size     string
	Location string
}

// FirewallFinder is what a provider offers to name the firewall of a cluster,
// for Terraform to take it over.
type FirewallFinder interface {
	// FirewallID returns the provider's id of the cluster's firewall, and
	// false when there is none.
	FirewallID(ctx context.Context, cluster, location string) (string, bool, error)
}

// Firewall is what a cluster's servers allow in. The provider applies it to
// every server labeled for the cluster, so a server created later is covered
// from its first second.
type Firewall struct {
	Cluster string
	// Location is where the cluster's servers are.
	Location string
	// Public are the TCP ports open to the internet.
	Public []int
	// PeerTCP and PeerUDP are open only to Peers, the cluster's own servers.
	PeerTCP []int
	PeerUDP []int
	Peers   []string
}

// Provider creates and deletes servers.
type Provider interface {
	// Check proves the token works.
	Check(ctx context.Context) error
	// SSHUser is the user minikloud logs in as on a server it created: the
	// image's own default user, which has the key from cloud-init and sudo.
	SSHUser() string
	Options(ctx context.Context) (Options, error)
	CreateServer(ctx context.Context, s ServerSpec) (Server, error)
	GetServer(ctx context.Context, id string) (Server, error)
	// DeleteServer deletes a server; one that is already gone is not an error.
	DeleteServer(ctx context.Context, id string) error
	// SetFirewall creates or updates the firewall of a cluster.
	SetFirewall(ctx context.Context, f Firewall) error
	DeleteFirewall(ctx context.Context, cluster, location string) error
}

// New returns the provider of a kind for a token.
func New(kind, token string) (Provider, error) {
	switch kind {
	case Hetzner:
		// MINIKLOUD_HETZNER_API points at another address of the API, for a
		// proxy or a test double.
		return NewHetzner(token, os.Getenv("MINIKLOUD_HETZNER_API")), nil
	case AWS:
		// MINIKLOUD_AWS_ENDPOINT points the EC2 client at another address, for
		// a test double.
		return NewAWS(token, os.Getenv("MINIKLOUD_AWS_ENDPOINT"))
	}
	return nil, fmt.Errorf("unknown cloud provider %q", kind)
}

// APIError is an error answer of a provider's API.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Code)
	}
	return e.Message
}

// IsNotFound reports whether err says something does not exist.
func IsNotFound(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Status == 404
}
