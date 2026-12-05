//go:build identityfixture

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/go-logr/logr"
	identity "github.com/tesserix/devai-sandbox-operator/operators/zitadel/api/v1alpha1"
	"github.com/tesserix/devai-sandbox-operator/operators/zitadel/internal/zitadelapi"
	"github.com/tesserix/devai-sandbox-operator/operators/zitadel/internal/zitadelorganization"
	"github.com/tesserix/devai-sandbox-operator/operators/zitadel/internal/zitadelproject"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"log/slog"
	"net/http"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func configureParentProject(ctx context.Context, config *rest.Config) error {
	manifest, err := readIdentityManifest()
	if err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = identity.AddToScheme(scheme)
	kube, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	project := &identity.ZitadelProject{TypeMeta: metav1.TypeMeta{APIVersion: identity.GroupVersion.String(), Kind: "ZitadelProject"}, ObjectMeta: metav1.ObjectMeta{Name: "helivanta", Namespace: "identity-operator"}, Spec: identity.ZitadelProjectSpec{DisplayName: "Helivanta", Organization: manifest.AdminOrgName, Access: &identity.ZitadelProjectAccess{Mode: "organization"}}}
	return kube.Patch(ctx, project, client.Apply, client.FieldOwner("helivanta-local-runtime"))
}

func runOperator(ctx context.Context) error {
	config, err := localKubeConfig("identity-operator")
	if err != nil {
		return err
	}
	manifest, err := readIdentityManifest()
	if err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = identity.AddToScheme(scheme)
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
	manager, err := ctrl.NewManager(config, ctrl.Options{Scheme: scheme, LeaderElection: false, HealthProbeBindAddress: ":8089", Metrics: metricsserver.Options{BindAddress: ":8088"}, Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{"identity-operator": {}}}})
	if err != nil {
		return err
	}
	remote, err := zitadelapi.NewClient(localIssuer, "auth.tesserix.localhost:20080", func() (string, error) {
		raw, e := os.ReadFile("/secrets/helivanta-seed.pat")
		if e != nil || len(raw) == 0 || len(raw) > 8192 {
			return "", errors.New("local native credential unavailable")
		}
		return strings.TrimSpace(string(raw)), nil
	})
	if err != nil {
		return err
	}
	if err = os.MkdirAll(localRoot+"/archive", 0700); err != nil {
		return err
	}
	activation, err := zitadelorganization.NewAPI("http://127.0.0.1:18787", func() (string, error) {
		raw, e := os.ReadFile(localRoot + "/identity-operator/onboarding-token")
		if e != nil {
			return "", errors.New("local activation credential unavailable")
		}
		return strings.TrimSpace(string(raw)), nil
	})
	if err != nil {
		return err
	}
	projects := zitadelproject.NewReconciler(manager.GetClient(), scheme, remote)
	organizations := zitadelorganization.NewReconciler(manager.GetClient(), remote, localArchive{localRoot + "/archive"}, map[string]string{"helivanta": "helivanta"}, activation)
	if err = ctrl.NewControllerManagedBy(manager).For(&identity.ZitadelProject{}).Complete(reconcile.Func(func(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
		return reconcile.Result{RequeueAfter: 5 * time.Second}, projects.Reconcile(ctx, request.NamespacedName)
	})); err != nil {
		return err
	}
	if err = ctrl.NewControllerManagedBy(manager).For(&identity.ZitadelOrganization{}).Complete(reconcile.Func(func(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
		return reconcile.Result{RequeueAfter: 5 * time.Minute}, organizations.Reconcile(ctx, request.NamespacedName)
	})); err != nil {
		return err
	}
	if err = manager.AddReadyzCheck("parent-project", func(request *http.Request) error {
		claim := &identity.ZitadelProject{}
		current, cancel := context.WithTimeout(request.Context(), 3*time.Second)
		defer cancel()
		if err := manager.GetAPIReader().Get(current, types.NamespacedName{Namespace: "identity-operator", Name: "helivanta"}, claim); err != nil {
			return err
		}
		if claim.Status.ProjectID != manifest.ProjectID || claim.Status.ObservedGeneration != claim.Generation || !meta.IsStatusConditionTrue(claim.Status.Conditions, "Ready") {
			return errors.New("local parent project is not verified")
		}
		return nil
	}); err != nil {
		return err
	}
	return manager.Start(ctx)
}
