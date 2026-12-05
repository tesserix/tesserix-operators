//go:build identityfixture

package main

import "testing"

func TestLocalRuntimeRequiresDevelopmentAndNativeLocalIdentity(t *testing.T) {
	for _, tc := range []struct {
		environment, enabled, issuer string
		allowed                      bool
	}{
		{"dev", "true", localIssuer, true},
		{"production", "true", localIssuer, false},
		{"test", "true", localIssuer, false},
		{"dev", "", localIssuer, false},
		{"dev", "false", localIssuer, false},
		{"dev", "true", "https://auth.tesserix.app", false},
	} {
		if (requireLocalRuntime(tc.environment, tc.enabled, tc.issuer) == nil) != tc.allowed {
			t.Fatal("local provisioning guard accepted unsafe configuration")
		}
	}
}

func TestControlPlaneNeverAdoptsAnAmbientCluster(t *testing.T) {
	t.Setenv("USE_EXISTING_CLUSTER", "true")
	t.Setenv("KUBECONFIG", "/unrelated/production/config")
	runtime := controlPlaneEnvironment()
	if runtime.UseExistingCluster == nil || *runtime.UseExistingCluster {
		t.Fatal("ambient cloud cluster was selected")
	}
	if runtime.ControlPlane.APIServer.SecureServing.Address != "local-kube-api" || runtime.ControlPlane.APIServer.SecureServing.Port != "6443" {
		t.Fatal("API authority changed")
	}
	if runtime.ControlPlane.Etcd.DataDir != "/local/etcd" || runtime.ControlPlane.APIServer.CertDir != "/local/pki" {
		t.Fatal("runtime stopped retaining its local identity state")
	}
}
