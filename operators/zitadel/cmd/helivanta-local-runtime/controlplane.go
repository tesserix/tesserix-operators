//go:build identityfixture

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	authentication "k8s.io/api/authentication/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	configapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func controlPlaneEnvironment() *envtest.Environment {
	existing := false
	api := &envtest.APIServer{CertDir: localRoot + "/pki", SecureServing: envtest.SecureServing{ListenAddr: envtest.ListenAddr{Address: "local-kube-api", Port: "6443"}}}
	api.Configure().Set("bind-address", "0.0.0.0").Set("advertise-address", "127.0.0.1").Set("service-account-issuer", localKubeURL).Set("api-audiences", localKubeURL)
	if ca, err := os.ReadFile(localRoot + "/ca.crt"); err == nil {
		api.SecureServing.CA = ca
	}
	etcd := &envtest.Etcd{DataDir: localRoot + "/etcd", URL: &url.URL{Scheme: "http", Host: "127.0.0.1:2379"}}
	etcd.Configure().Set("listen-peer-urls", "http://127.0.0.1:2380").Set("initial-advertise-peer-urls", "http://127.0.0.1:2380").Set("initial-cluster", "default=http://127.0.0.1:2380")
	return &envtest.Environment{UseExistingCluster: &existing, BinaryAssetsDirectory: "/envtest", ControlPlane: envtest.ControlPlane{APIServer: api, Etcd: etcd}, CRDDirectoryPaths: []string{"/crds"}, ErrorIfCRDPathMissing: true, ControlPlaneStartTimeout: 90 * time.Second, ControlPlaneStopTimeout: 20 * time.Second}
}

func writePrivate(file string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(file), ".runtime-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if _, err = temporary.Write(raw); err == nil {
		err = temporary.Sync()
	}
	closeErr := temporary.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, file)
}

func runControlPlane(ctx context.Context) error {
	for _, directory := range []string{localRoot, localRoot + "/pki", localRoot + "/etcd"} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
	}
	environment := controlPlaneEnvironment()
	config, err := environment.Start()
	if err != nil {
		return err
	}
	defer environment.Stop()
	if config.Host != localKubeURL && config.Host != localKubeURL+"/" {
		return errors.New("local API started with an unexpected authority")
	}
	if err = writePrivate(localRoot+"/ca.crt", config.CAData); err != nil {
		return err
	}
	if err = configureLocalWorkloads(ctx, config); err != nil {
		return err
	}
	if err = configureParentProject(ctx, config); err != nil {
		return err
	}
	tokens, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}
	if err = rotateLocalTokens(ctx, tokens, config.CAData); err != nil {
		return err
	}
	handler := http.NewServeMux()
	handler.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		current, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if _, err := tokens.CoreV1().Namespaces().Get(current, "identity-operator", metav1.GetOptions{}); err != nil {
			http.Error(w, "local API unavailable", 503)
			return
		}
		w.WriteHeader(200)
	})
	server := &http.Server{Addr: ":8087", Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- server.ListenAndServe() }()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return server.Shutdown(context.Background())
		case err := <-stopped:
			return err
		case <-ticker.C:
			if err = rotateLocalTokens(ctx, tokens, config.CAData); err != nil {
				return err
			}
		}
	}
}

func configureLocalWorkloads(ctx context.Context, config *rest.Config) error {
	scheme := runtime.NewScheme()
	_ = core.AddToScheme(scheme)
	_ = rbac.AddToScheme(scheme)
	kube, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	apply := func(object client.Object) error {
		return kube.Patch(ctx, object, client.Apply, client.FieldOwner("helivanta-local-runtime"))
	}
	for _, namespace := range []string{"helivanta", "onboarding", "identity-operator"} {
		if err = apply(&core.Namespace{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"}, ObjectMeta: metav1.ObjectMeta{Name: namespace}}); err != nil {
			return err
		}
	}
	accounts := []struct{ namespace, name string }{{"helivanta", "helivanta-api"}, {"onboarding", "onboarding-api"}, {"identity-operator", "zitadel-operator"}}
	for _, a := range accounts {
		if err = apply(&core.ServiceAccount{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"}, ObjectMeta: metav1.ObjectMeta{Namespace: a.namespace, Name: a.name}}); err != nil {
			return err
		}
	}
	const group = "rbac.authorization.k8s.io"
	if err = apply(&rbac.ClusterRole{TypeMeta: metav1.TypeMeta{APIVersion: group + "/v1", Kind: "ClusterRole"}, ObjectMeta: metav1.ObjectMeta{Name: "helivanta-local-token-review"}, Rules: []rbac.PolicyRule{{APIGroups: []string{"authentication.k8s.io"}, Resources: []string{"tokenreviews"}, Verbs: []string{"create"}}}}); err != nil {
		return err
	}
	if err = apply(&rbac.ClusterRoleBinding{TypeMeta: metav1.TypeMeta{APIVersion: group + "/v1", Kind: "ClusterRoleBinding"}, ObjectMeta: metav1.ObjectMeta{Name: "helivanta-local-token-review"}, RoleRef: rbac.RoleRef{APIGroup: group, Kind: "ClusterRole", Name: "helivanta-local-token-review"}, Subjects: []rbac.Subject{{Kind: "ServiceAccount", Namespace: "helivanta", Name: "helivanta-api"}, {Kind: "ServiceAccount", Namespace: "onboarding", Name: "onboarding-api"}}}); err != nil {
		return err
	}
	rules := []struct {
		name, account, namespace string
		resources                []string
	}{
		{"helivanta-local-claims", "onboarding-api", "onboarding", []string{"zitadelorganizations"}},
		{"helivanta-local-controller", "zitadel-operator", "identity-operator", []string{"zitadelorganizations", "zitadelorganizations/status", "zitadelprojects", "zitadelprojects/status"}},
	}
	for _, rule := range rules {
		if err = apply(&rbac.Role{TypeMeta: metav1.TypeMeta{APIVersion: group + "/v1", Kind: "Role"}, ObjectMeta: metav1.ObjectMeta{Name: rule.name, Namespace: "identity-operator"}, Rules: []rbac.PolicyRule{{APIGroups: []string{"identity.tesserix.app"}, Resources: rule.resources, Verbs: []string{"get", "list", "watch", "create", "update", "patch"}}}}); err != nil {
			return err
		}
		if err = apply(&rbac.RoleBinding{TypeMeta: metav1.TypeMeta{APIVersion: group + "/v1", Kind: "RoleBinding"}, ObjectMeta: metav1.ObjectMeta{Name: rule.name, Namespace: "identity-operator"}, RoleRef: rbac.RoleRef{APIGroup: group, Kind: "Role", Name: rule.name}, Subjects: []rbac.Subject{{Kind: "ServiceAccount", Namespace: rule.namespace, Name: rule.account}}}); err != nil {
			return err
		}
	}
	return nil
}

func rotateLocalTokens(ctx context.Context, kube *kubernetes.Clientset, ca []byte) error {
	workloads := []struct {
		directory, namespace, name string
		audiences                  map[string]string
	}{
		{"helivanta-api", "helivanta", "helivanta-api", map[string]string{"token": localKubeURL, "customer-onboarding/token": "helivanta-customer-onboarding"}},
		{"onboarding-api", "onboarding", "onboarding-api", map[string]string{"token": localKubeURL, "helivanta-token": "helivanta-provisioning"}},
		{"identity-operator", "identity-operator", "zitadel-operator", map[string]string{"token": localKubeURL, "onboarding-token": "onboarding-provisioning"}},
	}
	expiration := int64(3600)
	for _, workload := range workloads {
		for file, audience := range workload.audiences {
			token, err := kube.CoreV1().ServiceAccounts(workload.namespace).CreateToken(ctx, workload.name, &authentication.TokenRequest{Spec: authentication.TokenRequestSpec{Audiences: []string{audience}, ExpirationSeconds: &expiration}}, metav1.CreateOptions{})
			if err != nil {
				return err
			}
			if err = writePrivate(localRoot+"/"+workload.directory+"/"+file, []byte(token.Status.Token)); err != nil {
				return err
			}
		}
		if err := writePrivate(localRoot+"/"+workload.directory+"/ca.crt", ca); err != nil {
			return err
		}
		if err := writePrivate(localRoot+"/"+workload.directory+"/namespace", []byte(workload.namespace)); err != nil {
			return err
		}
		cluster := configapi.NewConfig()
		cluster.Clusters["helivanta-local"] = &configapi.Cluster{Server: localKubeURL, CertificateAuthority: localRoot + "/ca.crt"}
		cluster.AuthInfos["local-workload"] = &configapi.AuthInfo{TokenFile: localRoot + "/" + workload.directory + "/token"}
		cluster.Contexts["helivanta-local-qa"] = &configapi.Context{Cluster: "helivanta-local", AuthInfo: "local-workload", Namespace: workload.namespace}
		cluster.CurrentContext = "helivanta-local-qa"
		raw, err := clientcmd.Write(*cluster)
		if err != nil {
			return err
		}
		if err = writePrivate(localRoot+"/"+workload.directory+".kubeconfig", raw); err != nil {
			return err
		}
	}
	return nil
}
