package gorm_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	gormstore "github.com/kairos-io/kairos/auroraboot/internal/store/gorm"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
)

// SettleAfterReboot reads the node row and then writes the outcome in the same
// transaction. Under SQLite WAL a transaction that read first fails its write
// with "database is locked" (SQLITE_BUSY_SNAPSHOT) as soon as another
// connection commits in between, and busy_timeout does not retry that case.
// Heartbeats and phase updates commit all the time, so a node coming back from
// an upgrade can fail to settle.
//
// This spec records the current, wrong behaviour: the error shows up.
var _ = Describe("Gorm Store SettleAfterReboot racing other writers", func() {
	var (
		s   *gormstore.Store
		ctx context.Context
	)

	BeforeEach(func() {
		// A file-backed database, as in the concurrency spec: WAL and
		// busy_timeout behave differently in memory.
		var err error
		s, err = gormstore.New(filepath.Join(GinkgoT().TempDir(), "settle.db"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
		ctx = context.Background()
	})

	It("fails to settle an upgrade with 'database is locked' when a write commits between its read and its write", func() {
		const (
			iterations = 300
			writers    = 4
		)

		node := &store.ManagedNode{MachineID: "settling"}
		Expect(s.Register(ctx, node)).To(Succeed())
		others := make([]string, writers)
		for i := range others {
			o := &store.ManagedNode{MachineID: fmt.Sprintf("other-%d", i)}
			Expect(s.Register(ctx, o)).To(Succeed())
			others[i] = o.ID
		}

		// Each writer commits as fast as it can, on its own pooled
		// connection, to the settling node and to a node of its own.
		stop := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func(own string) {
				defer GinkgoRecover()
				defer wg.Done()
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					phase := store.PhaseOnline
					if n%2 == 1 {
						phase = store.PhaseOffline
					}
					// Writers may lose to each other as well; only the
					// settle result is under test.
					_ = s.UpdatePhase(ctx, node.ID, phase)
					_ = s.UpdatePhase(ctx, own, phase)
				}
			}(others[i])
		}

		var settleErrs []error
		start := time.Now()
		for i := 0; i < iterations; i++ {
			// Put the node back to an upgrade waiting for its boot.
			Expect(s.UnsafeDB().Model(&store.ManagedNode{}).Where("id = ?", node.ID).
				Updates(map[string]any{
					"upgrade_state":     store.UpgradeStatePending,
					"upgrade_reboot_at": time.Now().Add(-time.Minute),
				}).Error).To(Succeed())

			if err := s.SettleAfterReboot(ctx, node.ID, store.BootStateActive, time.Now()); err != nil {
				settleErrs = append(settleErrs, err)
			}
		}
		close(stop)
		wg.Wait()
		GinkgoWriter.Printf("settle failures: %d of %d in %s\n", len(settleErrs), iterations, time.Since(start))

		if len(settleErrs) > 0 {
			GinkgoWriter.Printf("first settle error: %v\n", settleErrs[0])
		}

		var locked []error
		for _, err := range settleErrs {
			if strings.Contains(strings.ToLower(err.Error()), "database is locked") {
				locked = append(locked, err)
			}
		}
		Expect(locked).NotTo(BeEmpty(),
			"SettleAfterReboot is expected to fail with 'database is locked' while writers commit between its read and write")
	})
})
