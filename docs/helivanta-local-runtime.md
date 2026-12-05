# Local Helivanta identity runtime

`go build -tags identityfixture ./operators/zitadel/cmd/helivanta-local-runtime`
builds development-only `apiserver` and `operator` modes. Both reject anything
except explicit development enablement and the fixed local Zitadel issuer.
Production entry points and reconciliation behavior are unchanged.

The control-plane mode starts real kube-apiserver/etcd processes, installs the
canonical project/organization CRDs and bootstraps exact local service accounts
and RBAC. It never adopts an ambient kubeconfig or existing cluster. Its owned
context is `helivanta-local-qa`; workloads use signed, audience-bound service
account tokens and real TokenReview. Tokens rotate through private directory
mounts. The etcd database, serving CA and service-account signing key persist.
This provides the API primitives needed by the owners; it does not run a scheduler
or host application Pods.

The operator mode runs the production project and organization reconcilers
against that API and the real local Zitadel. Readiness requires the existing
canonical Helivanta project to be current and native-verified; it never stamps a
parent project ready itself. Activation uses the production enrollment callback
with its own workload audience.

For local QA, archive revisions use a private filesystem adapter with atomic
create-only commits, fsync, content generations, read-only retained files,
conflicting-replay refusal and path-escape protection. Revisions survive process
restart. This adapter is not GCS and does not validate production retention holds;
production continues to use its existing held-cloud-object implementation.

Helivanta's Compose launcher keeps the Kubernetes API private, mounts only each
application's own workload credentials and retains runtime volumes on shutdown.
Never commit or print runtime kubeconfigs, signing keys or workload tokens.
