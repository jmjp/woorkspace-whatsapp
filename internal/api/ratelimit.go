package api

import (
	"sync"
	"time"
)

// rateLimiter é um contador de janela fixa por minuto, suficiente para conter
// um cliente descontrolado sem adicionar dependência externa.
type rateLimiter struct {
	mu         sync.Mutex
	limit      int
	window     time.Time
	count      int
	perKey     map[string]*keyCounter
	keyWindow  time.Duration
	maxKeySize int
}

type keyCounter struct {
	window time.Time
	count  int
}

func newRateLimiter(perMinute int) *rateLimiter {
	if perMinute <= 0 {
		perMinute = 240
	}
	return &rateLimiter{
		limit:      perMinute,
		window:     time.Now(),
		perKey:     make(map[string]*keyCounter),
		keyWindow:  time.Minute,
		maxKeySize: 512,
	}
}

// Allow consome uma unidade do limite global. Devolve false quando estourou e o
// tempo até a janela reabrir.
func (l *rateLimiter) Allow() (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Sub(l.window) >= time.Minute {
		l.window = now
		l.count = 0
	}
	if l.count >= l.limit {
		wait := time.Minute - now.Sub(l.window)
		if wait < 0 {
			wait = 0
		}
		return false, wait
	}
	l.count++
	return true, 0
}

// AllowKey consome uma unidade por chave de API (evita que uma chave use a
// cota inteira das outras).
func (l *rateLimiter) AllowKey(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(key) > l.maxKeySize {
		key = key[:l.maxKeySize]
	}
	now := time.Now()
	counter, ok := l.perKey[key]
	if !ok || now.Sub(counter.window) >= l.keyWindow {
		counter = &keyCounter{window: now}
		l.perKey[key] = counter
	}
	if counter.count >= l.limit {
		wait := l.keyWindow - now.Sub(counter.window)
		if wait < 0 {
			wait = 0
		}
		return false, wait
	}
	counter.count++
	if len(l.perKey) > 4096 {
		// Poda simples: janelas antigas não interessam.
		for name, item := range l.perKey {
			if now.Sub(item.window) >= l.keyWindow {
				delete(l.perKey, name)
			}
		}
	}
	return true, 0
}
