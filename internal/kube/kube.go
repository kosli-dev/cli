package kube

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/distribution/reference"
	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	clientQPS   = 50
	clientBurst = 100
)

// K8sEnvRequest represents the PUT request body to be sent to kosli from k8s
type K8sEnvRequest struct {
	Artifacts []*PodData `json:"artifacts"`
}

// PodData represents the harvested pod data
type PodData struct {
	PodName           string                  `json:"podName"`
	Namespace         string                  `json:"namespace"`
	Digests           map[string]string       `json:"digests"`
	CreationTimestamp int64                   `json:"creationTimestamp"`
	Owners            []metav1.OwnerReference `json:"owners"`
}

type K8SConnection struct {
	*kubernetes.Clientset
}

// NewPodData creates a PodData object from a k8s pod
func NewPodData(pod *corev1.Pod, logger *logger.Logger) (*PodData, error) {
	digests := make(map[string]string)

	creationTimestamp := pod.GetObjectMeta().GetCreationTimestamp()
	owners := pod.GetObjectMeta().GetOwnerReferences()
	containers := pod.Status.ContainerStatuses

	unusable := []string{}
	for _, cs := range containers {
		fingerprint, err := imageFingerprint(cs.ImageID)
		if err != nil {
			unusable = append(unusable, fmt.Sprintf("%s (%v)", cs.Name, err))
			continue
		}
		digests[artifactName(pod, cs)] = fingerprint
	}
	// an empty image ID is transient (image still pulling, kubelet status not yet
	// populated) and a malformed one is the runtime's doing; neither is a reason to
	// fail the snapshot. A pod with nothing to report is skipped rather than sent as
	// an artifact with no digests.
	if len(digests) == 0 {
		reason := ""
		if len(unusable) > 0 {
			reason = ": " + strings.Join(unusable, ", ")
		}
		logger.Warn("skipping %s pod %s in namespace %s as none of its containers has a usable image ID%s", pod.Status.Phase, pod.Name, pod.Namespace, reason)
		return nil, nil
	}
	if len(unusable) > 0 {
		logger.Warn("%s pod %s in namespace %s has containers without a usable image ID, reporting it without them: %s", pod.Status.Phase, pod.Name, pod.Namespace, strings.Join(unusable, ", "))
	}

	return &PodData{
		PodName:           pod.Name,
		Namespace:         pod.Namespace,
		Digests:           digests,
		CreationTimestamp: creationTimestamp.Unix(),
		Owners:            owners,
	}, nil
}

// artifactName is the name the artifact is reported under. containerd names an
// image record by the reference it was pulled with, so an image pulled by digest
// has no tagged name and the runtime reports its image ID instead. Fall back to
// the pod's own references then, preferring the spec image normalized to the form
// the runtime uses, so one image gets one name whether or not the node had it
// cached. See https://github.com/kosli-dev/cli/issues/1203
func artifactName(pod *corev1.Pod, cs corev1.ContainerStatus) string {
	if isNamed(cs.Image) {
		return cs.Image
	}
	for _, container := range pod.Spec.Containers {
		if container.Name != cs.Name {
			continue
		}
		if name, ok := normalizedTagName(container.Image); ok {
			return name
		}
	}
	if imageID := trimRuntimePrefix(cs.ImageID); isNamed(imageID) {
		return imageID
	}
	// nothing readable left; the runtime's name still beats no name at all
	if cs.Image != "" {
		return cs.Image
	}
	return trimRuntimePrefix(cs.ImageID)
}

// normalizedTagName turns a pod spec image into the tagged name the runtime would
// report for it, dropping any digest: the fingerprint already records that, and a
// name carrying its own digest can disagree with it. Reports false for an untagged
// reference, leaving the image ID as the better name.
func normalizedTagName(image string) (string, bool) {
	// ParseNormalizedNamed reads a bare digest as a repository with a tag:
	// sha256:8dd77ef... becomes docker.io/library/sha256 tagged 8dd77ef...
	if !isNamed(image) {
		return "", false
	}
	ref, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", false
	}
	tagged, ok := ref.(reference.Tagged)
	if !ok {
		return "", false
	}
	// not TagNameOnly: it defaults an untagged reference to :latest
	return reference.TrimNamed(ref).Name() + ":" + tagged.Tag(), true
}

// isNamed reports whether an image reference carries a repository, as opposed to
// being a bare digest such as sha256:8dd77ef...
func isNamed(image string) bool {
	if image == "" {
		return false
	}
	ref, err := reference.ParseAnyReference(image)
	if err != nil {
		return false
	}
	_, ok := ref.(reference.Named)
	return ok
}

// trimRuntimePrefix drops the docker-pullable:// or docker:// prefix that
// dockershim clusters put in front of an image ID.
func trimRuntimePrefix(imageID string) string {
	if _, rest, found := strings.Cut(imageID, "://"); found {
		return rest
	}
	return imageID
}

// imageFingerprint reduces a container status ImageID to the sha256 hex Kosli uses.
// Runtimes report it as a reference with a digest (docker.io/library/nginx@sha256:...)
// or a bare digest (sha256:...); dockershim clusters put either behind a
// docker-pullable:// or docker:// prefix.
func imageFingerprint(imageID string) (string, error) {
	if imageID == "" {
		return "", fmt.Errorf("empty image ID")
	}
	imageID = trimRuntimePrefix(imageID)
	ref, err := reference.ParseAnyReference(imageID)
	if err != nil {
		return "", fmt.Errorf("unparseable image ID %q: %w", imageID, err)
	}
	digested, ok := ref.(reference.Digested)
	if !ok {
		return "", fmt.Errorf("image ID %q has no digest", imageID)
	}
	return digest.Sha256Fingerprint(digested.Digest())
}

// NewK8sClientSet creates a k8s clientset
// if the kubeconfigPath is empty, it attempts to get an in-cluster client
func NewK8sClientSet(kubeconfigPath string) (*K8SConnection, error) {
	var config *rest.Config
	var err error
	if kubeconfigPath != "" {
		config, err = clientcmd.BuildConfigFromFlags("", kubeconfigPath)
		if err != nil {
			return nil, fmt.Errorf("could not build config from flags: %v ", err)
		}
	} else {
		// creates the in-cluster config
		config, err = rest.InClusterConfig()
		if err != nil {
			return nil, fmt.Errorf("could not build config from inside the cluster: %v ", err)
		}
	}

	// set the QPS and burst for the config to control the rate of requests to the API server
	//  defaults are 5 QPS and 10 burst which is too low for large clusters
	config.QPS = clientQPS
	config.Burst = clientBurst

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}

	return &K8SConnection{clientset}, nil
}

// GetPodsData lists pods in the target namespace(s) of a target cluster and creates a list of
// PodData objects for them
func (clientset *K8SConnection) GetPodsData(ctx context.Context, filter *filters.ResourceFilterOptions, logger *logger.Logger) ([]*PodData, error) {
	pods, err := clientset.listPods(ctx, filter, logger)
	if err != nil {
		return []*PodData{}, err
	}
	return ProcessPods(pods, logger)
}

// listPods lists the pods in the namespaces the filter keeps, or on the
// whole cluster when the filter names none. It returns all of them or an
// error, never the pods found before ctx was cancelled.
func (clientset *K8SConnection) listPods(ctx context.Context, filter *filters.ResourceFilterOptions, logger *logger.Logger) ([]corev1.Pod, error) {
	var (
		wg    sync.WaitGroup
		mutex = &sync.Mutex{}
	)

	if len(filter.IncludeNames) == 0 && len(filter.IncludeNamesRegex) == 0 &&
		len(filter.ExcludeNames) == 0 && len(filter.ExcludeNamesRegex) == 0 {
		list, err := clientset.Clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("could not list pods on cluster scope: %v ", err)
		}
		return list.Items, nil
	} else {
		list := &corev1.PodList{}
		filteredNamespaces, err := clientset.filterNamespaces(ctx, filter, logger)
		if err != nil {
			return nil, fmt.Errorf("could not filter namespaces: %v ", err)
		}

		logger.Info("scanning the following namespaces: %v ", filteredNamespaces)

		// run concurrently
		errs := make(chan error, 1) // Buffered only for the first error
		listCtx, cancel := context.WithCancel(ctx)
		defer cancel() // Make sure it's called to release resources even if no errors

		// semaphore to limit the number of concurrent requests to the API server
		sem := make(chan struct{}, (clientBurst/2)-1) // max concurrent requests: slightly lower than client's QPS to avoid throttling

		for _, ns := range filteredNamespaces {
			wg.Add(1)
			go func(ns string) {
				defer wg.Done()
				// acquire the semaphore, unless the listing has ended meanwhile
				select {
				case sem <- struct{}{}:
				case <-listCtx.Done():
					return
				}
				defer func() { <-sem }() // release the semaphore
				// Check if any error occurred in any other gorouties:
				select {
				case <-listCtx.Done():
					return // Error somewhere, terminate
				default: // Default is must to avoid blocking
				}

				pods, err := clientset.getPodsInNamespace(listCtx, ns)
				if err != nil {
					// Non-blocking send of error
					select {
					case errs <- err:
					default:
					}
					cancel() // send cancel signal to goroutines
					return
				}
				mutex.Lock()
				list.Items = append(list.Items, pods...)
				mutex.Unlock()

			}(ns)
		}

		wg.Wait()
		// Return (first) error, if any:
		select {
		case err := <-errs:
			return nil, err
		default:
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		return list.Items, nil
	}
}

// ProcessPods returns the PodData of the Running and Failed pods among pods.
func ProcessPods(pods []corev1.Pod, logger *logger.Logger) ([]*PodData, error) {
	podsData := []*PodData{}
	var (
		wg    sync.WaitGroup
		mutex = &sync.Mutex{}
	)

	errs := make(chan error, 1) // Buffered only for the first error
	var failed atomic.Bool

	for _, pod := range pods {
		wg.Add(1)
		go func(pod corev1.Pod) {
			defer wg.Done()

			// Check if any error occurred in any other goroutines:
			if failed.Load() {
				return
			}

			// only report running or failed pods
			if pod.Status.Phase == corev1.PodRunning || pod.Status.Phase == corev1.PodFailed {
				data, err := NewPodData(&pod, logger)
				if err != nil {
					// Non-blocking send of error
					select {
					case errs <- err:
					default:
					}
					failed.Store(true)
					return
				}
				// Only append if data is not nil (NewPodData returns nil for skipped pods)
				if data != nil {
					mutex.Lock()
					podsData = append(podsData, data)
					mutex.Unlock()
				}
			}
		}(pod)
	}
	wg.Wait()
	// Return (first) error, if any:
	if failed.Load() {
		return podsData, <-errs
	}
	return podsData, nil
}

// filterNamespaces filters a super set of namespaces by including or excluding a subset of namespaces using regex patterns.
func (clientset *K8SConnection) filterNamespaces(ctx context.Context, filter *filters.ResourceFilterOptions, logger *logger.Logger) ([]string, error) {
	if len(filter.IncludeNamesRegex) == 0 && len(filter.ExcludeNamesRegex) == 0 {
		if len(filter.IncludeNames) > 0 {
			// cloned for the same reason Compile clones them: the caller keeps the
			// options, and the result must not alias a slice they can still change
			return slices.Clone(filter.IncludeNames), nil
		}
	}
	result := []string{}
	// get all namespaces in the cluster
	nsList, err := clientset.GetClusterNamespaces(ctx)
	if err != nil {
		return result, err
	}

	for _, ns := range nsList {
		result = append(result, ns.Name)
	}
	if !filter.IsSet() {
		return result, nil
	}
	return selectNamespaces(result, filter, logger)
}

// selectNamespaces returns the names that filter includes, in the order given.
func selectNamespaces(names []string, filter *filters.ResourceFilterOptions, logger *logger.Logger) ([]string, error) {
	// compile the filter patterns once, instead of once per namespace
	compiledFilter := filter.Compile()

	selected := []string{}
	for _, name := range names {
		included, err := compiledFilter.ShouldInclude(name)
		if err != nil {
			return selected, err
		}
		if included {
			selected = append(selected, name)
		}
	}
	compiledFilter.WarnIfLeftOutAll(len(names), len(selected), "namespaces in the cluster", logger)
	return selected, nil
}

// getPodsInNamespace get pods in a specific namespace in a cluster
func (clientset *K8SConnection) getPodsInNamespace(ctx context.Context, namespace string) ([]corev1.Pod, error) {
	podlist, err := clientset.Clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return []corev1.Pod{}, fmt.Errorf("could not list pods on namespace %s: %v ", namespace, err)
	}
	return podlist.Items, nil
}

// GetClusterNamespaces gets a namespace list from the cluster
func (clientset *K8SConnection) GetClusterNamespaces(ctx context.Context) ([]corev1.Namespace, error) {

	namespaces, err := clientset.Clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return []corev1.Namespace{}, fmt.Errorf("could not list namespaces on cluster scope: %v ", err)
	}

	return namespaces.Items, nil
}
