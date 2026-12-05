//go:build identityfixture

// Local runtime uses a real Kubernetes API and the production identity reconcilers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const localIssuer = "http://auth.tesserix.localhost:20080"
const localKubeURL = "https://local-kube-api:6443"
const localRoot = "/local"

type identityManifest struct {
	ProjectID       string `json:"projectId"`
	AdminOrgID      string `json:"adminOrgId"`
	AdminOrgName    string `json:"adminOrgName,omitempty"`
	MachineUserID   string `json:"machineUserId,omitempty"`
	MachineClientID string `json:"machineClientId,omitempty"`
}

func requireLocalRuntime(environment, enabled, issuer string) error {
	if environment != "dev" || enabled != "true" || issuer != localIssuer {
		return errors.New("local provisioning requires explicit isolated development identity")
	}
	return nil
}
func localKubeConfig(account string) (*rest.Config, error) {
	if account != "identity-operator" && account != "onboarding-api" {
		return nil, errors.New("unknown local workload")
	}
	config, err := clientcmd.BuildConfigFromFlags("", localRoot+"/"+account+".kubeconfig")
	if err != nil {
		return nil, errors.New("local workload configuration unavailable")
	}
	if strings.TrimSuffix(config.Host, "/") != localKubeURL || config.Insecure || config.CAFile != "/local/ca.crt" || config.Proxy != nil || config.Impersonate.UserName != "" || config.ExecProvider != nil || config.AuthProvider != nil || config.BearerTokenFile != localRoot+"/"+account+"/token" {
		return nil, errors.New("local workload escaped its owned API")
	}
	return config, nil
}
func readIdentityManifest() (identityManifest, error) {
	var result identityManifest
	file, err := os.Open("/secrets/identity-fixture.json")
	if err != nil {
		return result, err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 8193))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF || result.ProjectID == "" || result.AdminOrgID == "" || result.AdminOrgName == "" {
		return result, errors.New("local identity manifest unavailable")
	}
	return result, nil
}
func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := requireLocalRuntime(os.Getenv("HELIVANTA_ENV"), os.Getenv("HELIVANTA_LOCAL_ONBOARDING"), os.Getenv("ZITADEL_ISSUER_URL")); err != nil {
		slog.Error("local runtime refused", "error", err)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	var err error
	if len(os.Args) != 2 {
		err = errors.New("choose apiserver or operator")
	} else {
		switch os.Args[1] {
		case "apiserver":
			err = runControlPlane(ctx)
		case "operator":
			err = runOperator(ctx)
		default:
			err = fmt.Errorf("unknown local runtime mode")
		}
	}
	if err != nil {
		slog.Error("local runtime stopped", "error", err)
		os.Exit(1)
	}
}
