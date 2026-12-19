package main

type StartupItem struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"` // app, service, task
	Name    string  `json:"name"`
	Command string  `json:"command"`
	Where   string  `json:"where"`
	Enabled bool    `json:"enabled"`
	Mode    string  `json:"mode,omitempty"` // services
	Trigger string  `json:"trigger,omitempty"`
	Admin   bool    `json:"admin"`
	Running bool    `json:"running"`
	Mem     uint64  `json:"mem"`
	CPUSecs float64 `json:"cpuSecs"`
	Impact  string  `json:"impact"` // High, Medium, Low, Not running
	Undo    bool    `json:"undo"`
	Protect string  `json:"protect,omitempty"` // reason it shouldn't be changed
	exe     string
	pid     uint32
}

type TweakView struct {
	ID      string   `json:"id"`
	Group   string   `json:"group"`
	Name    string   `json:"name"`
	Desc    string   `json:"desc"`
	Note    string   `json:"note,omitempty"`
	Admin   bool     `json:"admin"`
	Rec     bool     `json:"rec"`
	On      bool     `json:"on"`
	Partial bool     `json:"partial"`
	Status  string   `json:"status,omitempty"`
	Undo    bool     `json:"undo"` // Jetkit has an original value saved
	Details []string `json:"details"`
}

func impactOf(running bool, mem uint64, cpu float64) string {
	switch {
	case !running:
		return "Not running"
	case mem >= 300<<20 || cpu >= 60:
		return "High"
	case mem >= 80<<20 || cpu >= 10:
		return "Medium"
	}
	return "Low"
}
