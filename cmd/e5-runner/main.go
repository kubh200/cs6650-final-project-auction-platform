// Command e5-runner automates the ECS task-failure and recovery experiment.
// It sustains a fixed GET workload, stops one API task, samples ECS and ALB
// health until a replacement is healthy, and writes reproducible evidence.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/experiment"
)

type config struct {
	BaseURL         string
	Cluster         string
	Service         string
	TargetGroupARN  string
	LoadBalancerARN string
	Region          string
	RPS             int
	Workers         int
	Auctions        int
	Warmup          time.Duration
	PostRecovery    time.Duration
	MaxRecovery     time.Duration
	SampleInterval  time.Duration
	CloudWatchWait  time.Duration
	ResultsRoot     string
	Label           string
}

type ecsClient interface {
	ListTasks(context.Context, *ecs.ListTasksInput, ...func(*ecs.Options)) (*ecs.ListTasksOutput, error)
	DescribeTasks(context.Context, *ecs.DescribeTasksInput, ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error)
	DescribeServices(context.Context, *ecs.DescribeServicesInput, ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error)
	StopTask(context.Context, *ecs.StopTaskInput, ...func(*ecs.Options)) (*ecs.StopTaskOutput, error)
}

type elbClient interface {
	DescribeTargetHealth(context.Context, *elasticloadbalancingv2.DescribeTargetHealthInput, ...func(*elasticloadbalancingv2.Options)) (*elasticloadbalancingv2.DescribeTargetHealthOutput, error)
}

type requestRecord struct {
	At        time.Time `json:"at"`
	Status    int       `json:"status"`
	LatencyMS float64   `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

type timelineRecord struct {
	At               time.Time `json:"at"`
	ElapsedMS        int64     `json:"elapsed_ms"`
	RunningTasks     int32     `json:"running_tasks"`
	PendingTasks     int32     `json:"pending_tasks"`
	HealthyTargets   int       `json:"healthy_targets"`
	UnhealthyTargets int       `json:"unhealthy_targets"`
	TaskIDs          []string  `json:"task_ids"`
	ReplacementSeen  bool      `json:"replacement_seen"`
}

type summary struct {
	RunID                 string                  `json:"run_id"`
	Label                 string                  `json:"label"`
	GitCommit             string                  `json:"git_commit"`
	BaseURL               string                  `json:"base_url"`
	Cluster               string                  `json:"cluster"`
	Service               string                  `json:"service"`
	TargetGroupARN        string                  `json:"target_group_arn"`
	StoppedTaskARN        string                  `json:"stopped_task_arn"`
	OriginalTaskARNs      []string                `json:"original_task_arns"`
	FailureInjectedAt     time.Time               `json:"failure_injected_at"`
	ReplacementSeenMS     int64                   `json:"replacement_seen_ms"`
	FullRecoveryMS        int64                   `json:"full_recovery_ms"`
	MinimumRunningTasks   int32                   `json:"minimum_running_tasks"`
	MinimumHealthyTargets int                     `json:"minimum_healthy_targets"`
	TotalRequests         int                     `json:"total_requests"`
	HTTP2xx               int                     `json:"http_2xx"`
	HTTP4xx               int                     `json:"http_4xx"`
	HTTP5xx               int                     `json:"http_5xx"`
	NetworkErrors         int                     `json:"network_errors"`
	BeforeFailure         experiment.Distribution `json:"before_failure_latency"`
	DuringRecovery        experiment.Distribution `json:"during_recovery_latency"`
	AfterRecovery         experiment.Distribution `json:"after_recovery_latency"`
	Overall               experiment.Distribution `json:"overall_latency"`
	StartedAt             time.Time               `json:"started_at"`
	CompletedAt           time.Time               `json:"completed_at"`
}

type recorder struct {
	mu       sync.Mutex
	requests []requestRecord
}

func (r *recorder) add(record requestRecord) {
	r.mu.Lock()
	r.requests = append(r.requests, record)
	r.mu.Unlock()
}

func (r *recorder) snapshot() []requestRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]requestRecord(nil), r.requests...)
}

func main() {
	cfg := parseFlags()
	ctx := context.Background()
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Region))
	if err != nil {
		fatalf("load AWS configuration: %v", err)
	}
	ecsAPI := ecs.NewFromConfig(awsCfg)
	elbAPI := elasticloadbalancingv2.NewFromConfig(awsCfg)

	runID := time.Now().UTC().Format("20060102T150405.000000000Z")
	dir := filepath.Join(cfg.ResultsRoot, runID+"-"+cfg.Label)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fatalf("create results directory: %v", err)
	}

	api := experiment.NewAPIClient(cfg.BaseURL)
	auctionIDs := make([]string, cfg.Auctions)
	for i := range auctionIDs {
		auctionIDs[i] = fmt.Sprintf("e5-%s-%03d", strings.ReplaceAll(runID, ".", "-"), i)
		if err := api.CreateAuction(ctx, auctionIDs[i], 1, time.Now().UTC().Add(30*time.Minute)); err != nil {
			fatalf("prepare auction: %v", err)
		}
	}

	desired, running, pending, err := serviceCounts(ctx, ecsAPI, cfg.Cluster, cfg.Service)
	if err != nil {
		fatalf("describe API service: %v", err)
	}
	if desired < 2 || running != desired || pending != 0 {
		fatalf("API service is not ready: desired=%d running=%d pending=%d", desired, running, pending)
	}
	healthy, unhealthy, err := targetCounts(ctx, elbAPI, cfg.TargetGroupARN)
	if err != nil {
		fatalf("describe target health: %v", err)
	}
	if healthy != int(desired) || unhealthy != 0 {
		fatalf("ALB targets are not ready: healthy=%d unhealthy=%d desired=%d", healthy, unhealthy, desired)
	}

	originalTasks, err := runningTaskARNs(ctx, ecsAPI, cfg.Cluster, cfg.Service)
	if err != nil {
		fatalf("list API tasks: %v", err)
	}
	if len(originalTasks) < 2 {
		fatalf("need at least two running API tasks, got %d", len(originalTasks))
	}
	sort.Strings(originalTasks)
	stoppedTask := originalTasks[0]

	startedAt := time.Now().UTC()
	loadCtx, cancelLoad := context.WithCancel(ctx)
	var loadWait sync.WaitGroup
	records := &recorder{}
	startLoad(loadCtx, &loadWait, cfg, auctionIDs, records)
	time.Sleep(cfg.Warmup)

	failureAt := time.Now().UTC()
	if _, err := ecsAPI.StopTask(ctx, &ecs.StopTaskInput{
		Cluster: aws.String(cfg.Cluster),
		Task:    aws.String(stoppedTask),
		Reason:  aws.String("E5 automated failure-recovery experiment"),
	}); err != nil {
		cancelLoad()
		loadWait.Wait()
		fatalf("stop task: %v", err)
	}

	timeline := make([]timelineRecord, 0, 300)
	minRunning := desired
	minHealthy := int(desired)
	replacementSeenAt := time.Time{}
	recoveredAt := time.Time{}
	stableSamples := 0
	deadline := failureAt.Add(cfg.MaxRecovery)
	for time.Now().Before(deadline) {
		time.Sleep(cfg.SampleInterval)
		desiredNow, runningNow, pendingNow, err := serviceCounts(ctx, ecsAPI, cfg.Cluster, cfg.Service)
		if err != nil {
			cancelLoad()
			loadWait.Wait()
			fatalf("sample ECS service: %v", err)
		}
		tasks, err := runningTaskARNs(ctx, ecsAPI, cfg.Cluster, cfg.Service)
		if err != nil {
			cancelLoad()
			loadWait.Wait()
			fatalf("sample ECS tasks: %v", err)
		}
		healthyNow, unhealthyNow, err := targetCounts(ctx, elbAPI, cfg.TargetGroupARN)
		if err != nil {
			cancelLoad()
			loadWait.Wait()
			fatalf("sample ALB targets: %v", err)
		}
		replacementSeen := hasReplacement(originalTasks, tasks)
		if replacementSeen && replacementSeenAt.IsZero() {
			replacementSeenAt = time.Now().UTC()
		}
		minRunning = min(minRunning, runningNow)
		minHealthy = min(minHealthy, healthyNow)
		timeline = append(timeline, timelineRecord{
			At: time.Now().UTC(), ElapsedMS: time.Since(failureAt).Milliseconds(),
			RunningTasks: runningNow, PendingTasks: pendingNow,
			HealthyTargets: healthyNow, UnhealthyTargets: unhealthyNow,
			TaskIDs: shortTaskIDs(tasks), ReplacementSeen: replacementSeen,
		})
		if desiredNow == desired && runningNow == desired && pendingNow == 0 && healthyNow == int(desired) && unhealthyNow == 0 && replacementSeen {
			stableSamples++
			if stableSamples >= 3 {
				recoveredAt = time.Now().UTC()
				break
			}
		} else {
			stableSamples = 0
		}
	}
	if recoveredAt.IsZero() {
		cancelLoad()
		loadWait.Wait()
		_ = writeTimeline(filepath.Join(dir, "timeline.csv"), timeline)
		fatalf("service did not fully recover within %s; partial results: %s", cfg.MaxRecovery, dir)
	}

	time.Sleep(cfg.PostRecovery)
	cancelLoad()
	loadWait.Wait()
	completedAt := time.Now().UTC()
	requests := records.snapshot()
	report := buildSummary(runID, cfg, originalTasks, stoppedTask, startedAt, failureAt, replacementSeenAt, recoveredAt, completedAt, minRunning, minHealthy, requests)

	if err := writeRequests(filepath.Join(dir, "requests.csv"), requests); err != nil {
		fatalf("write requests: %v", err)
	}
	if err := writeTimeline(filepath.Join(dir, "timeline.csv"), timeline); err != nil {
		fatalf("write timeline: %v", err)
	}
	if err := writeJSON(filepath.Join(dir, "summary.json"), report); err != nil {
		fatalf("write summary: %v", err)
	}

	if cfg.CloudWatchWait > 0 {
		time.Sleep(cfg.CloudWatchWait)
		metrics := []experiment.Metric{
			{Label: "alb_request_count", Namespace: "AWS/ApplicationELB", Name: "RequestCount", Dimensions: map[string]string{"LoadBalancer": arnSuffix(cfg.LoadBalancerARN, "loadbalancer/")}, Stat: "Sum"},
			{Label: "alb_target_5xx", Namespace: "AWS/ApplicationELB", Name: "HTTPCode_Target_5XX_Count", Dimensions: map[string]string{"LoadBalancer": arnSuffix(cfg.LoadBalancerARN, "loadbalancer/"), "TargetGroup": arnSuffix(cfg.TargetGroupARN, "targetgroup/")}, Stat: "Sum"},
			{Label: "alb_elb_5xx", Namespace: "AWS/ApplicationELB", Name: "HTTPCode_ELB_5XX_Count", Dimensions: map[string]string{"LoadBalancer": arnSuffix(cfg.LoadBalancerARN, "loadbalancer/")}, Stat: "Sum"},
			{Label: "alb_target_response_max", Namespace: "AWS/ApplicationELB", Name: "TargetResponseTime", Dimensions: map[string]string{"LoadBalancer": arnSuffix(cfg.LoadBalancerARN, "loadbalancer/")}, Stat: "Maximum"},
		}
		metrics = append(metrics, experiment.StandardMetrics(experiment.MetricTargets{Cluster: cfg.Cluster, APIService: cfg.Service})...)
		metricsReport, err := experiment.CollectMetrics(ctx, cloudwatch.NewFromConfig(awsCfg), metrics, startedAt, completedAt, 60)
		if err != nil {
			fatalf("collect CloudWatch metrics: %v", err)
		}
		if err := writeJSON(filepath.Join(dir, "cloudwatch.json"), metricsReport); err != nil {
			fatalf("write CloudWatch metrics: %v", err)
		}
	}

	fmt.Printf("E5 passed: recovery=%dms 5xx=%d requests=%d results=%s\n", report.FullRecoveryMS, report.HTTP5xx, report.TotalRequests, dir)
}

func parseFlags() config {
	var cfg config
	flag.StringVar(&cfg.BaseURL, "base-url", os.Getenv("BASE_URL"), "auction API base URL")
	flag.StringVar(&cfg.Cluster, "cluster", envOrDefault("CLUSTER", "online-auction-cluster"), "ECS cluster name")
	flag.StringVar(&cfg.Service, "service", envOrDefault("API_SERVICE", "online-auction-api-service"), "ECS API service name")
	flag.StringVar(&cfg.TargetGroupARN, "target-group-arn", os.Getenv("TARGET_GROUP_ARN"), "ALB target group ARN")
	flag.StringVar(&cfg.LoadBalancerARN, "load-balancer-arn", os.Getenv("ALB_ARN"), "ALB ARN")
	flag.StringVar(&cfg.Region, "region", envOrDefault("AWS_REGION", "us-west-2"), "AWS region")
	flag.IntVar(&cfg.RPS, "rps", 100, "total target requests per second")
	flag.IntVar(&cfg.Workers, "workers", 32, "maximum concurrent HTTP requests")
	flag.IntVar(&cfg.Auctions, "auctions", 32, "number of auctions read by the load")
	flag.DurationVar(&cfg.Warmup, "warmup", 30*time.Second, "load warmup before stopping a task")
	flag.DurationVar(&cfg.PostRecovery, "post-recovery", 20*time.Second, "load duration after full recovery")
	flag.DurationVar(&cfg.MaxRecovery, "max-recovery", 5*time.Minute, "maximum recovery wait")
	flag.DurationVar(&cfg.SampleInterval, "sample-interval", time.Second, "ECS/ALB sampling interval")
	flag.DurationVar(&cfg.CloudWatchWait, "cloudwatch-wait", 2*time.Minute, "wait for CloudWatch publication; 0 disables")
	flag.StringVar(&cfg.ResultsRoot, "results-dir", "results/e5", "root results directory")
	flag.StringVar(&cfg.Label, "label", "failure-recovery", "run label")
	flag.Parse()
	if cfg.BaseURL == "" || cfg.TargetGroupARN == "" || cfg.LoadBalancerARN == "" {
		fatalf("-base-url, -target-group-arn, and -load-balancer-arn are required")
	}
	if cfg.RPS < 1 || cfg.Workers < 1 || cfg.Auctions < 1 || cfg.SampleInterval <= 0 {
		fatalf("rps, workers, auctions, and sample-interval must be positive")
	}
	return cfg
}

func startLoad(ctx context.Context, wg *sync.WaitGroup, cfg config, auctions []string, records *recorder) {
	jobs := make(chan int, cfg.Workers*2)
	client := &http.Client{Timeout: 10 * time.Second, Transport: http.DefaultTransport.(*http.Transport).Clone()}
	var sequence atomic.Uint64
	for range cfg.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				at := time.Now().UTC()
				started := time.Now()
				request, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.BaseURL, "/")+"/auctions/"+auctions[index%len(auctions)], nil)
				response, err := client.Do(request)
				// cancelLoad is the normal end of the measurement window. Requests
				// interrupted by that cancellation are client shutdown artifacts,
				// not service/network failures, so omit them from experiment data.
				if err != nil && ctx.Err() != nil && errors.Is(err, context.Canceled) {
					continue
				}
				record := requestRecord{At: at, LatencyMS: float64(time.Since(started).Microseconds()) / 1000}
				if err != nil {
					record.Error = err.Error()
				} else {
					record.Status = response.StatusCode
					_, _ = io.Copy(io.Discard, response.Body)
					response.Body.Close()
				}
				records.add(record)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(jobs)
		interval := time.Second / time.Duration(cfg.RPS)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				index := int(sequence.Add(1) - 1)
				select {
				case jobs <- index:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
}

func serviceCounts(ctx context.Context, client ecsClient, cluster, service string) (int32, int32, int32, error) {
	output, err := client.DescribeServices(ctx, &ecs.DescribeServicesInput{Cluster: aws.String(cluster), Services: []string{service}})
	if err != nil || len(output.Services) != 1 {
		return 0, 0, 0, fmt.Errorf("describe services: %w", err)
	}
	s := output.Services[0]
	return s.DesiredCount, s.RunningCount, s.PendingCount, nil
}

func runningTaskARNs(ctx context.Context, client ecsClient, cluster, service string) ([]string, error) {
	listed, err := client.ListTasks(ctx, &ecs.ListTasksInput{Cluster: aws.String(cluster), ServiceName: aws.String(service), DesiredStatus: ecstypes.DesiredStatusRunning})
	if err != nil {
		return nil, err
	}
	if len(listed.TaskArns) == 0 {
		return nil, nil
	}
	described, err := client.DescribeTasks(ctx, &ecs.DescribeTasksInput{Cluster: aws.String(cluster), Tasks: listed.TaskArns})
	if err != nil {
		return nil, err
	}
	var tasks []string
	for _, task := range described.Tasks {
		if aws.ToString(task.LastStatus) == "RUNNING" {
			tasks = append(tasks, aws.ToString(task.TaskArn))
		}
	}
	return tasks, nil
}

func targetCounts(ctx context.Context, client elbClient, targetGroupARN string) (int, int, error) {
	output, err := client.DescribeTargetHealth(ctx, &elasticloadbalancingv2.DescribeTargetHealthInput{TargetGroupArn: aws.String(targetGroupARN)})
	if err != nil {
		return 0, 0, err
	}
	healthy, unhealthy := 0, 0
	for _, description := range output.TargetHealthDescriptions {
		if description.TargetHealth != nil && description.TargetHealth.State == elbtypes.TargetHealthStateEnumHealthy {
			healthy++
		} else {
			unhealthy++
		}
	}
	return healthy, unhealthy, nil
}

func hasReplacement(original, current []string) bool {
	known := make(map[string]struct{}, len(original))
	for _, task := range original {
		known[task] = struct{}{}
	}
	for _, task := range current {
		if _, exists := known[task]; !exists {
			return true
		}
	}
	return false
}

func shortTaskIDs(tasks []string) []string {
	result := make([]string, len(tasks))
	for i, task := range tasks {
		result[i] = task[strings.LastIndex(task, "/")+1:]
	}
	sort.Strings(result)
	return result
}

func buildSummary(runID string, cfg config, original []string, stopped string, started, failure, replacement, recovered, completed time.Time, minRunning int32, minHealthy int, requests []requestRecord) summary {
	report := summary{RunID: runID, Label: cfg.Label, GitCommit: gitCommit(), BaseURL: cfg.BaseURL, Cluster: cfg.Cluster, Service: cfg.Service, TargetGroupARN: cfg.TargetGroupARN, StoppedTaskARN: stopped, OriginalTaskARNs: original, FailureInjectedAt: failure, MinimumRunningTasks: minRunning, MinimumHealthyTargets: minHealthy, TotalRequests: len(requests), StartedAt: started, CompletedAt: completed}
	if !replacement.IsZero() {
		report.ReplacementSeenMS = replacement.Sub(failure).Milliseconds()
	}
	report.FullRecoveryMS = recovered.Sub(failure).Milliseconds()
	var before, during, after, all []float64
	for _, request := range requests {
		all = append(all, request.LatencyMS)
		switch {
		case request.At.Before(failure):
			before = append(before, request.LatencyMS)
		case request.At.Before(recovered):
			during = append(during, request.LatencyMS)
		default:
			after = append(after, request.LatencyMS)
		}
		switch {
		case request.Error != "":
			report.NetworkErrors++
		case request.Status >= 500:
			report.HTTP5xx++
		case request.Status >= 400:
			report.HTTP4xx++
		case request.Status >= 200:
			report.HTTP2xx++
		}
	}
	report.BeforeFailure = experiment.Summarize(before)
	report.DuringRecovery = experiment.Summarize(during)
	report.AfterRecovery = experiment.Summarize(after)
	report.Overall = experiment.Summarize(all)
	return report
}

func writeRequests(path string, records []requestRecord) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	w := csv.NewWriter(file)
	defer w.Flush()
	_ = w.Write([]string{"timestamp", "status", "latency_ms", "error"})
	for _, r := range records {
		_ = w.Write([]string{r.At.Format(time.RFC3339Nano), strconv.Itoa(r.Status), fmt.Sprintf("%.3f", r.LatencyMS), r.Error})
	}
	return w.Error()
}

func writeTimeline(path string, records []timelineRecord) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	w := csv.NewWriter(file)
	defer w.Flush()
	_ = w.Write([]string{"timestamp", "elapsed_ms", "running_tasks", "pending_tasks", "healthy_targets", "unhealthy_targets", "replacement_seen", "task_ids"})
	for _, r := range records {
		_ = w.Write([]string{r.At.Format(time.RFC3339Nano), strconv.FormatInt(r.ElapsedMS, 10), strconv.FormatInt(int64(r.RunningTasks), 10), strconv.FormatInt(int64(r.PendingTasks), 10), strconv.Itoa(r.HealthyTargets), strconv.Itoa(r.UnhealthyTargets), strconv.FormatBool(r.ReplacementSeen), strings.Join(r.TaskIDs, ";")})
	}
	return w.Error()
}

func writeJSON(path string, value any) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func arnSuffix(arn, marker string) string {
	index := strings.Index(arn, marker)
	if index < 0 {
		return arn
	}
	return arn[index+len(marker):]
}

func gitCommit() string {
	value := os.Getenv("GIT_COMMIT")
	if value != "" {
		return value
	}
	return "unknown"
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
