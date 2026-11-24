package schemas

import (
	"fmt"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyAdapterBaseURLs = "adapter_base_urls"
	keyAdmission       = "admission"
	keyBenchmarkMap    = "benchmark_map"
	keyBenchmarkSource = "benchmark_source"
	keyRouteOrder      = "route_order"
	keyTaskTypeMap     = "task_type_map"

	// Model registry.
	defaultBenchmarkFetchMs   = 30000
	defaultModelRegCostTolPct = 5.0
	defaultModelRegPriceDays  = 90
	defaultModelRegPriceTol   = 0.05
	defaultModelRegTimeoutMs  = 15000
	defaultModelRegTopN       = 25
)

// ModelRegistryAdmission holds [model_registry.admission] settings.
type ModelRegistryAdmission struct {
	TopN            int
	KeepNativeWhole bool
}

// BenchmarkSourceConfig holds [model_registry.benchmark_source] settings.
type BenchmarkSourceConfig struct {
	Enabled           bool
	DatasetURL        string
	TrackedBenchmarks []string
	RefreshCron       string
	FetchTimeoutMs    int
}

// ModelRegistryRoutePolicy selects how model routes are ordered.
type ModelRegistryRoutePolicy string

// ModelRegistryRoutePolicy values match the kept reference strings.
const (
	RoutePolicyCheapest    ModelRegistryRoutePolicy = "cheapest"
	RoutePolicyReliability ModelRegistryRoutePolicy = "reliability"
	RoutePolicyNativeFirst ModelRegistryRoutePolicy = "native_first"
	RoutePolicyUserOrder   ModelRegistryRoutePolicy = "user_order"
)

// ParseModelRegistryRoutePolicy validates a ModelRegistryRoutePolicy string.
func ParseModelRegistryRoutePolicy(raw string) (ModelRegistryRoutePolicy, error) {
	switch ModelRegistryRoutePolicy(raw) {
	case RoutePolicyCheapest, RoutePolicyReliability, RoutePolicyNativeFirst, RoutePolicyUserOrder:
		return ModelRegistryRoutePolicy(raw), nil
	default:
		return "", fmt.Errorf("invalid route policy %q", raw)
	}
}

// ModelRegistryConfig holds the optional [model_registry] block.
type ModelRegistryConfig struct {
	Enabled                    bool
	CatalogRefreshCron         string
	PricingRefreshCron         string
	PriceStalenessMaxDays      int
	RefreshTimeoutMs           int
	RefreshOnStart             bool
	Admission                  ModelRegistryAdmission
	RoutePolicy                ModelRegistryRoutePolicy
	RoutePolicyPriceTolerance  float64
	RouteOrder                 map[string][]string
	BenchmarkSource            BenchmarkSourceConfig
	CostDivergenceTolerancePct float64
	BenchmarkMap               map[leaf.TaskType][]string
	TaskTypeMap                map[string]leaf.TaskType
	UsageTiebreak              bool
	AdapterBaseURLs            map[string]string
}

// Benchmark names a benchmark that the model registry tracks.
type Benchmark string

// Benchmark values are the benchmarks that the default registry tracks.
const (
	BenchmarkSweBenchVerified Benchmark = "swe_bench_verified"
	BenchmarkSweBenchPro      Benchmark = "swe_bench_pro"
	BenchmarkGPQA             Benchmark = "gpqa"
)

func defaultModelRegistryConfig() ModelRegistryConfig {
	return ModelRegistryConfig{
		Enabled:                   false,
		CatalogRefreshCron:        "0 */6 * * *",
		PricingRefreshCron:        "0 3 * * *",
		PriceStalenessMaxDays:     defaultModelRegPriceDays,
		RefreshTimeoutMs:          defaultModelRegTimeoutMs,
		RefreshOnStart:            false,
		Admission:                 ModelRegistryAdmission{TopN: defaultModelRegTopN, KeepNativeWhole: true},
		RoutePolicy:               RoutePolicyCheapest,
		RoutePolicyPriceTolerance: defaultModelRegPriceTol,
		RouteOrder:                map[string][]string{},
		BenchmarkSource: BenchmarkSourceConfig{
			Enabled:           true,
			DatasetURL:        "https://models.dev/models.json",
			TrackedBenchmarks: benchmarkNames(BenchmarkSweBenchVerified, BenchmarkSweBenchPro, BenchmarkGPQA),
			RefreshCron:       "0 5 * * 0",
			FetchTimeoutMs:    defaultBenchmarkFetchMs,
		},
		CostDivergenceTolerancePct: defaultModelRegCostTolPct,
		BenchmarkMap: map[leaf.TaskType][]string{
			leaf.TaskTypeFeature:  benchmarkNames(BenchmarkSweBenchVerified),
			leaf.TaskTypeBugfix:   benchmarkNames(BenchmarkSweBenchVerified),
			leaf.TaskTypeRefactor: benchmarkNames(BenchmarkSweBenchVerified, BenchmarkSweBenchPro),
			leaf.TaskTypeTest:     benchmarkNames(BenchmarkSweBenchVerified),
			leaf.TaskTypeAnalysis: benchmarkNames(BenchmarkGPQA),
		},
		TaskTypeMap:     map[string]leaf.TaskType{},
		UsageTiebreak:   false,
		AdapterBaseURLs: map[string]string{},
	}
}

func decodeModelRegistryConfigValue(val Value, base Path) (ModelRegistryConfig, error) {
	known := []string{
		keyEnabled, "catalog_refresh_cron", "pricing_refresh_cron", "price_staleness_max_days",
		"refresh_timeout_ms", "refresh_on_start", keyAdmission, "route_policy",
		"route_policy_price_tolerance", keyRouteOrder, keyBenchmarkSource,
		"cost_divergence_tolerance_pct", keyBenchmarkMap, keyTaskTypeMap,
		"usage_tiebreak", keyAdapterBaseURLs,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ModelRegistryConfig{}, &ValidationError{Issues: issues}
	}
	out := defaultModelRegistryConfig()
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.CatalogRefreshCron, issues = optionalStringDefault(
		kept, "catalog_refresh_cron", out.CatalogRefreshCron, base, issues,
	)
	out.PricingRefreshCron, issues = optionalStringDefault(
		kept, "pricing_refresh_cron", out.PricingRefreshCron, base, issues,
	)
	out.PriceStalenessMaxDays, issues = optionalIntDefault(
		kept, "price_staleness_max_days", out.PriceStalenessMaxDays, minInt(1), base, issues,
	)
	out.RefreshTimeoutMs, issues = optionalIntDefault(
		kept, "refresh_timeout_ms", out.RefreshTimeoutMs, minInt(1), base, issues,
	)
	out.RefreshOnStart, issues = optionalBool(kept, "refresh_on_start", out.RefreshOnStart, base, issues)
	if av, ok := kept[keyAdmission]; ok {
		out.Admission, issues = decodeModelRegistryAdmission(
			av, out.Admission, base.Append(KeySeg(keyAdmission)), issues,
		)
	}
	out.RoutePolicy, issues = optionalEnumDefault(
		kept, "route_policy", out.RoutePolicy, ParseModelRegistryRoutePolicy, base, issues,
	)
	out.RoutePolicyPriceTolerance, issues = optionalFloatDefault(
		kept, "route_policy_price_tolerance", out.RoutePolicyPriceTolerance, minFloat(0), base, issues,
	)
	if _, ok := kept[keyRouteOrder]; ok {
		out.RouteOrder, issues = optionalStringSliceMap(kept, keyRouteOrder, base, issues)
	}
	if bv, ok := kept[keyBenchmarkSource]; ok {
		out.BenchmarkSource, issues = decodeBenchmarkSourceConfig(
			bv, out.BenchmarkSource, base.Append(KeySeg(keyBenchmarkSource)), issues,
		)
	}
	out.CostDivergenceTolerancePct, issues = optionalFloatDefault(
		kept, "cost_divergence_tolerance_pct", out.CostDivergenceTolerancePct, minFloat(0), base, issues,
	)
	if bmv, ok := kept[keyBenchmarkMap]; ok {
		out.BenchmarkMap, issues = decodeBenchmarkMap(bmv, base.Append(KeySeg(keyBenchmarkMap)), issues)
	}
	if tmv, ok := kept[keyTaskTypeMap]; ok {
		out.TaskTypeMap, issues = decodeTaskTypeMap(tmv, base.Append(KeySeg(keyTaskTypeMap)), issues)
	}
	out.UsageTiebreak, issues = optionalBool(kept, "usage_tiebreak", out.UsageTiebreak, base, issues)
	if _, ok := kept[keyAdapterBaseURLs]; ok {
		out.AdapterBaseURLs, issues = optionalStringMap(kept, keyAdapterBaseURLs, base, issues)
	}
	if len(issues) > 0 {
		return ModelRegistryConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeModelRegistryAdmission(
	val Value,
	fallback ModelRegistryAdmission,
	base Path,
	issues []Issue,
) (ModelRegistryAdmission, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{"top_n", "keep_native_whole"}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.TopN, issues = optionalIntDefault(kept, "top_n", out.TopN, minInt(1), base, issues)
	out.KeepNativeWhole, issues = optionalBool(kept, "keep_native_whole", out.KeepNativeWhole, base, issues)
	return out, issues
}

func decodeBenchmarkSourceConfig(
	val Value,
	fallback BenchmarkSourceConfig,
	base Path,
	issues []Issue,
) (BenchmarkSourceConfig, []Issue) {
	known := []string{keyEnabled, "dataset_url", "tracked_benchmarks", "refresh_cron", "fetch_timeout_ms"}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.DatasetURL, issues = optionalStringDefault(kept, "dataset_url", out.DatasetURL, base, issues)
	out.TrackedBenchmarks, issues = optionalStringSliceDefault(
		kept, "tracked_benchmarks", out.TrackedBenchmarks, base, issues,
	)
	out.RefreshCron, issues = optionalStringDefault(kept, "refresh_cron", out.RefreshCron, base, issues)
	out.FetchTimeoutMs, issues = optionalIntDefault(
		kept, "fetch_timeout_ms", out.FetchTimeoutMs, minInt(1), base, issues,
	)
	return out, issues
}

func decodeBenchmarkMap(val Value, base Path, issues []Issue) (map[leaf.TaskType][]string, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[leaf.TaskType][]string, len(val.Fields))
	for _, k := range sortedKeys(val.Fields) {
		v := val.Fields[k]
		kp := base.Append(KeySeg(k))
		tt, err := leaf.ParseTaskType(k)
		if err != nil {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidValue, Message: err.Error()})
			continue
		}
		if v.Kind != KindList {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidType, Message: msgExpectedArray})
			continue
		}
		list := make([]string, 0, len(v.Items))
		for i, item := range v.Items {
			if item.Kind != KindString {
				issues = append(issues, Issue{
					Path: kp.Append(IndexSeg(i)), Code: IssueInvalidType, Message: msgExpectedString,
				})
				continue
			}
			list = append(list, item.Text)
		}
		out[tt] = list
	}
	return out, issues
}

func decodeTaskTypeMap(val Value, base Path, issues []Issue) (map[string]leaf.TaskType, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]leaf.TaskType, len(val.Fields))
	for _, k := range sortedKeys(val.Fields) {
		v := val.Fields[k]
		tt, err := parseEnumField(v, base.Append(KeySeg(k)), leaf.ParseTaskType)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out[k] = tt
	}
	return out, issues
}

func benchmarkNames(names ...Benchmark) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = string(name)
	}
	return out
}
