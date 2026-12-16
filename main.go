/*
Copyright 2021.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"context"
	"crypto/tls"
	"flag"
	"os"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/selection"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/openshift-kni/cluster-group-upgrades-operator/controllers"
	talmadmission "github.com/openshift-kni/cluster-group-upgrades-operator/pkg/admission"
	ranv1alpha1 "github.com/openshift-kni/cluster-group-upgrades-operator/pkg/api/clustergroupupgrades/v1alpha1"
	ibguv1alpha1 "github.com/openshift-kni/cluster-group-upgrades-operator/pkg/api/imagebasedgroupupgrades/v1alpha1"
	ocpv1 "github.com/openshift/api/config/v1"
	utiltls "github.com/openshift/controller-runtime-common/pkg/tls"
	policiesv1 "open-cluster-management.io/governance-policy-propagator/api/v1"

	operatorsv1alpha1 "github.com/operator-framework/api/pkg/operators/v1alpha1"
	actionv1beta1 "github.com/stolostron/cluster-lifecycle-api/action/v1beta1"
	viewv1beta1 "github.com/stolostron/cluster-lifecycle-api/view/v1beta1"

	clusterv1 "open-cluster-management.io/api/cluster/v1"
	clusterv1beta1 "open-cluster-management.io/api/cluster/v1beta1"
	mwv1 "open-cluster-management.io/api/work/v1"
	mwv1alpha1 "open-cluster-management.io/api/work/v1alpha1"
	//+kubebuilder:scaffold:imports
)

// +kubebuilder:rbac:groups=config.openshift.io,resources=apiservers,verbs=get;list;watch

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(ocpv1.AddToScheme(scheme))
	utilruntime.Must(clusterv1.Install(scheme))
	utilruntime.Must(clusterv1beta1.Install(scheme))
	utilruntime.Must(mwv1.Install(scheme))
	utilruntime.Must(mwv1alpha1.Install(scheme))
	utilruntime.Must(policiesv1.AddToScheme(scheme))
	utilruntime.Must(ranv1alpha1.AddToScheme(scheme))
	utilruntime.Must(ibguv1alpha1.AddToScheme(scheme))
	utilruntime.Must(viewv1beta1.AddToScheme(scheme))
	utilruntime.Must(actionv1beta1.AddToScheme(scheme))
	utilruntime.Must(operatorsv1alpha1.AddToScheme(scheme))
	//+kubebuilder:scaffold:scheme
}

func main() {
	var metricsAddr string
	var enableLeaderElection bool
	var probeAddr string
	var skipTLSProfile bool
	var metricsCertDir string
	var webhookCertDir string

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&skipTLSProfile, "skip-tls-profile", false,
		"Skip fetching TLS profile from OpenShift API server. "+
			"Use this flag when running on vanilla Kubernetes.")
	flag.StringVar(&metricsCertDir, "metrics-tls-cert-dir", "",
		"The directory containing the tls.crt and tls.key.")
	flag.StringVar(&webhookCertDir, "webhook-tls-cert-dir", "/tmp/k8s-webhook-server/serving-certs",
		"Directory containing the admission webhook tls.crt and tls.key.")
	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	controllerNamespace := os.Getenv("POD_NAMESPACE")
	controllerSA := os.Getenv("POD_SERVICE_ACCOUNT")
	if controllerNamespace == "" || controllerSA == "" {
		setupLog.Error(nil, "POD_NAMESPACE and POD_SERVICE_ACCOUNT must identify the TALM controller service account")
		os.Exit(1)
	}

	cfg := ctrl.GetConfigOrDie()

	// Create a Kubernetes client to fetch the TLS profile.
	k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		setupLog.Error(err, "unable to create Kubernetes client")
		os.Exit(1)
	}

	var tlsConfig func(*tls.Config)
	var tlsSecurityProfileSpec ocpv1.TLSProfileSpec

	// Fetch the TLS profile from the APIServer resource if not skipped.
	if !skipTLSProfile {
		tlsSecurityProfileSpec, err = utiltls.FetchAPIServerTLSProfile(context.Background(), k8sClient)
		if err != nil {
			setupLog.Error(err, "unable to get TLS profile from API server")
			os.Exit(1)
		}

		// Create the TLS configuration function for the server endpoints.
		var unsupportedCiphers []string
		tlsConfig, unsupportedCiphers = utiltls.NewTLSConfigFromProfile(tlsSecurityProfileSpec)
		if len(unsupportedCiphers) > 0 {
			setupLog.Info("TLS configuration contains unsupported ciphers that will be ignored", "ciphers", unsupportedCiphers)
		}
	} else {
		setupLog.Info("Skipping TLS profile fetch from OpenShift API server (running on vanilla Kubernetes)")
		// Use a default TLS configuration for vanilla Kubernetes
		tlsConfig = func(c *tls.Config) {
			c.MinVersion = tls.VersionTLS12
		}
	}

	ibguLabelReq, err := labels.NewRequirement(
		"openshift-cluster-group-upgrades/clusterGroupUpgrade", selection.Exists, []string{})
	if err != nil {
		setupLog.Error(err, "bad label selector")
		os.Exit(1)
	}
	selector := labels.NewSelector().Add(*ibguLabelReq)

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		WebhookServer: webhook.NewServer(webhook.Options{
			Port: 9443, CertDir: webhookCertDir,
			TLSOpts: []func(*tls.Config){tlsConfig},
		}),
		Scheme:                 scheme,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "9a2365a3.openshift.io",
		Metrics: server.Options{
			BindAddress:    metricsAddr,
			SecureServing:  metricsCertDir != "",
			FilterProvider: filters.WithAuthenticationAndAuthorization,
			TLSOpts:        []func(*tls.Config){tlsConfig},
			CertDir:        metricsCertDir,
		},
		Cache: cache.Options{
			ByObject: map[client.Object]cache.ByObject{
				&mwv1.ManifestWork{}: {
					Label: selector,
				},
			},
		},
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	mgr.GetWebhookServer().Register(talmadmission.Path, &admission.Webhook{Handler: &talmadmission.Authorization{
		Reader:         mgr.GetAPIReader(),
		ControllerUser: "system:serviceaccount:" + controllerNamespace + ":" + controllerSA,
	}})
	if err := mgr.AddReadyzCheck("admission-webhook", mgr.GetWebhookServer().StartedChecker()); err != nil {
		setupLog.Error(err, "unable to set up webhook readiness check")
		os.Exit(1)
	}

	if err = (&controllers.ClusterGroupUpgradeReconciler{
		Client: mgr.GetClient(),
		Log:    ctrl.Log.WithName("controllers").WithName("ClusterGroupUpgrade"),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "ClusterGroupUpgrade")
		os.Exit(1)
	}
	//+kubebuilder:scaffold:builder

	if err = (&controllers.ManagedClusterForCguReconciler{
		Client: mgr.GetClient(),
		Log:    ctrl.Log.WithName("controllers").WithName("ManagedClusterForCGU"),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "ManagedClusterForCGU")
		os.Exit(1)
	}

	if err = (&controllers.IBGUReconciler{
		Client: mgr.GetClient(),
		// APIReader is the manager's uncached client, used for the IBGU pre-flight reads
		// so informer-cache lag cannot produce a false terminal block (CNF-30176).
		APIReader: mgr.GetAPIReader(),
		Log:       ctrl.Log.WithName("controllers").WithName("ImageBasedGroupUpgrade"),
		Scheme:    mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "ImageBasedGroupUpgrade")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	// Create a context that can be cancelled when there is a need to shut down the manager.
	ctx, cancel := context.WithCancel(ctrl.SetupSignalHandler())
	// Ensure the context is cancelled when the program exits.
	defer cancel()

	// Set up the TLS security profile watcher controller only if not skipped.
	// This will trigger a graceful shutdown when the TLS profile changes.
	if !skipTLSProfile {
		if err := (&utiltls.SecurityProfileWatcher{
			Client:                mgr.GetClient(),
			InitialTLSProfileSpec: tlsSecurityProfileSpec,
			OnProfileChange: func(ctx context.Context, oldTLSProfileSpec, newTLSProfileSpec ocpv1.TLSProfileSpec) {
				setupLog.Info("TLS profile has changed, initiating a shutdown to reload it",
					"old profile", oldTLSProfileSpec,
					"new profile", newTLSProfileSpec,
				)
				cancel()
			},
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create TLS security profile watcher controller")
			//nolint:gocritic,exitAfterDefer
			os.Exit(1)
		}
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		setupLog.Error(err, "problem running manager")
		//nolint:gocritic,exitAfterDefer
		os.Exit(1)
	}
}
