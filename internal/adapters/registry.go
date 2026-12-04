package adapters

import (
	"sort"
	"sync"

	"arrivaltracker/internal/rules"
)

// Registry 适配器注册表，对应 Python 版 app/adapters/__init__.py。
type Registry struct {
	adapters map[string]Adapter
	closers  []func()
}

// NewRegistry 构建包含全部适配器的注册表。
func NewRegistry() *Registry {
	cathay := NewCathayAdapter()
	playwright := NewPlaywrightAdapter()
	aircanada := NewAirCanadaAdapter()
	airchina := NewAirChinaAdapter()
	turkish := NewTurkishAdapter()
	airnz := NewAirNZAdapter()
	awbhub := NewAWBHubAdapter()

	registry := &Registry{
		adapters: map[string]Adapter{
			"demo":             &DemoAdapter{},
			"http":             &HTTPAdapter{},
			"playwright":       playwright,
			"koreanair":        NewKoreanAirAdapter(),
			"cathay":           cathay,
			"aircanada":        aircanada,
			"aircanada_portal": NewAirCanadaPortalAdapter(aircanada),
			"chinaairlines":    NewChinaAirlinesAdapter(),
			"icargo":           NewICargoAdapter(),
			"yunfreight":       NewYunFreightAdapter(),
			"cargojet":         NewCargoJetAdapter(),
			"xiamenair":        NewXiamenAirAdapter(),
			"iagcargo":         NewIAGCargoAdapter(),
			"westjet":          NewWestJetAdapter(),
			"evaair":           NewEvaAirAdapter(),
			"ceair":            NewCEAIRAdapter(),
			"csair":            NewCSAIRAdapter(),
			"pal":              NewPALAdapter(),
			"airchina":         airchina,
			"virgin":           NewVirginAdapter(),
			"turkish":          turkish,
			"airnz":            airnz,
			"awbhub":           awbhub,
			"ethiopian":        NewEthiopianAdapter(),
		},
	}
	registry.closers = append(registry.closers, cathay.Close, playwright.Close, aircanada.Close, airchina.Close, turkish.Close, airnz.Close, awbhub.Close)
	return registry
}

// NewRegistryWith 用指定的适配器集合构造注册表（测试用）。
func NewRegistryWith(adapters map[string]Adapter) *Registry {
	return &Registry{adapters: adapters}
}

// Get 按规则里的 adapter 名称取适配器。
func (r *Registry) Get(name string) (Adapter, error) {
	adapter, ok := r.adapters[name]
	if !ok {
		return nil, Errorf("未知适配器：%s", name)
	}
	return adapter, nil
}

// Names 返回全部已注册的适配器名称（排序）。
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.adapters))
	for name := range r.adapters {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CloseAll 释放适配器持有的资源（应用退出时调用）。
func (r *Registry) CloseAll() {
	for _, closer := range r.closers {
		closer()
	}
}

var (
	defaultRegistry *Registry
	defaultOnce     sync.Once
)

// Default 返回进程级适配器注册表。
func Default() *Registry {
	defaultOnce.Do(func() { defaultRegistry = NewRegistry() })
	return defaultRegistry
}

// CloseDefault 关闭进程级注册表持有的资源。
func CloseDefault() {
	if defaultRegistry != nil {
		defaultRegistry.CloseAll()
	}
}

// 确保规则里能识别的适配器都确实实现了接口。
var _ Adapter = (*HTTPAdapter)(nil)
var _ Adapter = (*DemoAdapter)(nil)
var _ Adapter = (*PlaywrightAdapter)(nil)
var _ Adapter = (*KoreanAirAdapter)(nil)
var _ Adapter = (*CathayAdapter)(nil)
var _ Adapter = (*ICargoAdapter)(nil)
var _ Adapter = (*EvaAirAdapter)(nil)
var _ Adapter = (*CargoJetAdapter)(nil)
var _ Adapter = (*XiamenAirAdapter)(nil)
var _ Adapter = (*IAGCargoAdapter)(nil)
var _ Adapter = (*WestJetAdapter)(nil)
var _ Adapter = (*YunFreightAdapter)(nil)
var _ Adapter = (*CEAIRAdapter)(nil)
var _ Adapter = (*CSAIRAdapter)(nil)
var _ Adapter = (*PALAdapter)(nil)
var _ Adapter = (*AirChinaAdapter)(nil)
var _ Adapter = (*VirginAdapter)(nil)
var _ Adapter = (*TurkishAdapter)(nil)

// 保证规则白名单与注册表一致（编译期无检查，运行时由测试覆盖）。
var _ = rules.SupportedAdapters
