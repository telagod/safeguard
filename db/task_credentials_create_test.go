package db

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTaskCredentialCreateIsAtomic(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	label := fmt.Sprintf("credential-create-%d", time.Now().UnixNano())
	account := func(name, note string) TaskCredentialInput {
		return TaskCredentialInput{Domain: label + ".invalid", Username: name, Note: note}
	}
	create := func(last TaskCredentialInput) (*Task, error) {
		return d.CreateTaskWithOptions(label, "synthetic", TaskCreateOptions{
			Credentials: []TaskCredentialInput{account("first", ""), last},
		})
	}
	assertAbsent := func() {
		t.Helper()
		var tasks, explorations, accounts int
		if err := d.QueryRow(`SELECT
			(SELECT count(*) FROM tasks WHERE description=$1),
			(SELECT count(*) FROM explorations WHERE description=$1),
			(SELECT count(*) FROM task_credentials WHERE domain=$2)`, label, label+".invalid").Scan(&tasks, &explorations, &accounts); err != nil {
			t.Fatal(err)
		}
		if tasks != 0 || explorations != 0 || accounts != 0 {
			t.Fatalf("partial task left behind: tasks=%d explorations=%d accounts=%d", tasks, explorations, accounts)
		}
	}
	if task, err := create(account("   ", "")); task != nil || !errors.Is(err, ErrTaskCredentialInvalid) {
		t.Fatal("invalid second input must reject the task before persistence")
	}
	assertAbsent()
	// PostgreSQL rejects a NUL byte in text. This fails during the second
	// INSERT after both inputs passed validation and the first was written.
	if task, err := create(account("second", "synthetic\x00note")); task != nil || err == nil || !strings.Contains(err.Error(), "credential 2") || strings.Contains(err.Error(), "synthetic") {
		t.Fatal("second storage error must be reported without account material")
	}
	assertAbsent()
	task, err := create(account("second", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM task_credentials WHERE task_id=$1 AND domain=$2`, task.ID, label+".invalid").Scan(&count); err != nil || count != 2 {
		t.Fatalf("committed accounts=%d, err=%v", count, err)
	}
}
