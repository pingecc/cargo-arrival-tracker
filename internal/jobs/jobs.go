// Package jobs 批量查询任务（内存任务表 + 并发控制），对应 Python 版 app/jobs.py。
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"sort"
	"sync"
	"time"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/query"
	"arrivaltracker/internal/store"
)

type entry struct {
	inputIndex int
	batchIndex int
	result     model.Result
}

// Job 一次批量查询任务。
type Job struct {
	ID         string
	AWBs       []string
	Total      int
	Done       int
	Status     string
	Error      *string
	CreatedAt  string
	FinishedAt *string

	mu      sync.Mutex
	entries []entry
}

// Add 追加一条结果。
func (j *Job) Add(inputIndex, batchIndex int, result model.Result) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, entry{inputIndex: inputIndex, batchIndex: batchIndex, result: result})
}

// IncrementDone 完成一个运单号。
func (j *Job) IncrementDone() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Done++
}

// Finish 标记任务结束。
func (j *Job) Finish(status string, message *string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Status = status
	j.Error = message
	finished := time.Now().Format("2006-01-02 15:04:05")
	j.FinishedAt = &finished
}

// Results 按「输入顺序 + 批次顺序」展平，并编好显示用序号。
func (j *Job) Results() []model.Result {
	j.mu.Lock()
	ordered := make([]entry, len(j.entries))
	copy(ordered, j.entries)
	j.mu.Unlock()

	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].inputIndex != ordered[right].inputIndex {
			return ordered[left].inputIndex < ordered[right].inputIndex
		}
		return ordered[left].batchIndex < ordered[right].batchIndex
	})

	results := make([]model.Result, 0, len(ordered))
	for index := range ordered {
		result := ordered[index].result
		result.Seq = model.Int(index + 1)
		results = append(results, result)
	}
	return results
}

// Snapshot 任务快照（供 /api/batch/{job_id} 输出）。
func (j *Job) Snapshot() map[string]any {
	results := j.Results()

	j.mu.Lock()
	done := j.Done
	status := j.Status
	errorText := j.Error
	finishedAt := j.FinishedAt
	j.mu.Unlock()

	return map[string]any{
		"job_id":      j.ID,
		"status":      status,
		"total":       j.Total,
		"done":        done,
		"rows":        len(results),
		"created_at":  j.CreatedAt,
		"finished_at": finishedAt,
		"error":       errorText,
		"results":     results,
	}
}

// Store 任务表。
type Store struct {
	mu       sync.Mutex
	jobs     map[string]*Job
	queryer  *query.Queryer
	history  *store.History
	settings *config.Settings
}

// NewStore 构造任务表。
func NewStore(settings *config.Settings, queryer *query.Queryer, history *store.History) *Store {
	return &Store{
		jobs:     map[string]*Job{},
		queryer:  queryer,
		history:  history,
		settings: settings,
	}
}

// Start 启动一个批量任务。
func (s *Store) Start(awbs []string) *Job {
	job := &Job{
		ID:        newID(),
		AWBs:      awbs,
		Total:     len(awbs),
		Status:    "running",
		CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
	}

	s.mu.Lock()
	s.jobs[job.ID] = job
	s.pruneLocked()
	s.mu.Unlock()

	go s.run(job)
	return job
}

// Get 按 ID 取任务。
func (s *Store) Get(id string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[id]
}

func (s *Store) run(job *Job) {
	concurrency := 4
	if s.settings != nil && s.settings.MaxConcurrency > 0 {
		concurrency = s.settings.MaxConcurrency
	}
	semaphore := make(chan struct{}, concurrency)
	var waitGroup sync.WaitGroup

	for index, raw := range job.AWBs {
		waitGroup.Add(1)
		go func(inputIndex int, awbNumber string) {
			defer waitGroup.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()

			results := s.queryer.Query(context.Background(), awbNumber)
			for batchIndex, result := range results {
				job.Add(inputIndex, batchIndex, result)
			}
			job.IncrementDone()
		}(index, raw)
	}
	waitGroup.Wait()

	job.Finish("done", nil)
	// 全部结束后统一入历史，保证批次行连续、序号正确
	if s.history != nil {
		if err := s.history.Save(job.Results(), &job.ID); err != nil {
			log.Printf("保存查询历史失败（%s）：%v", job.ID, err)
		}
	}
}

func (s *Store) pruneLocked() {
	if len(s.jobs) <= 100 {
		return
	}
	finished := make([]*Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		job.mu.Lock()
		if job.Status != "running" {
			finished = append(finished, job)
		}
		job.mu.Unlock()
	}
	sort.Slice(finished, func(left, right int) bool {
		return finished[left].CreatedAt < finished[right].CreatedAt
	})
	remove := len(s.jobs) - 100
	for index := 0; index < remove && index < len(finished); index++ {
		delete(s.jobs, finished[index].ID)
	}
}

func newID() string {
	buffer := make([]byte, 6)
	if _, err := rand.Read(buffer); err != nil {
		return time.Now().Format("150405") + "000000"
	}
	return hex.EncodeToString(buffer)
}
