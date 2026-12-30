package kb_test

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

const backfillIssueURL = "https://github.com/acme/app/issues/42"

func TestIssueDocsSharedBuilderPreservesSyncFields(t *testing.T) {
	item := &kb.IngestItem{
		Repo: "trailing/", Number: 42, Title: "Compose error",
		Body: strings.Repeat("error ", 11), HTMLURL: backfillIssueURL,
	}
	createdAt := " 2026-12-21T00:00:00+00:00 "
	docs := kb.IssueDocs(item, createdAt)
	if len(docs) != 1 {
		t.Fatalf("short Issue should produce one chunk: %d", len(docs))
	}
	doc := docs[0]
	if doc.DocID != "https:__github.com_acme_app_issues_42#c0" ||
		doc.URL != backfillIssueURL || doc.Source != kb.IngestDocSource ||
		doc.Title != "Compose error" || doc.Stack != "" || doc.ChunkIndex != 0 ||
		doc.CreatedAt != createdAt {
		t.Fatalf("shared Issue builder changed traceability fields: %+v", doc)
	}
	if !strings.HasPrefix(doc.Text, "Compose error\n\n") ||
		!strings.Contains(doc.Text, strings.TrimSpace(strings.Repeat("error ", 11))) {
		t.Fatalf("shared Issue builder dropped canonical text: %q", doc.Text)
	}
}

func backfillDocs(url string, count int, marker string) []kb.KBDoc {
	docs := make([]kb.KBDoc, 0, count)
	for index := 0; index < count; index++ {
		docs = append(docs, kb.KBDoc{
			DocID: strings.ReplaceAll(url+kb.IngestDocIDSeparator+strconv.Itoa(index), "/", "_"),
			URL:   url, Title: "Compose error", Source: kb.IngestDocSource,
			Text: marker + strconv.Itoa(index), ChunkIndex: index,
		})
	}
	return docs
}

func TestReplaceIssueDocsAtomicallyShrinksOldDocument(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	oldDocs := backfillDocs(backfillIssueURL, 4, "old-")
	if _, err := store.IndexDocs(oldDocs); err != nil {
		t.Fatal(err)
	}
	newDocs := backfillDocs(backfillIssueURL, 2, "new-")
	if count, err := store.ReplaceIssueDocs(backfillIssueURL, newDocs); err != nil || count != 2 {
		t.Fatalf("replace count=%d err=%v", count, err)
	}
	conn, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var chunks, fts int
	if err := conn.QueryRow(
		"SELECT count(*) FROM kb_chunks c JOIN kb_fts f ON f.doc_id=c.doc_id WHERE f.url=?",
		backfillIssueURL,
	).Scan(&chunks); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow("SELECT count(*) FROM kb_fts WHERE url=?", backfillIssueURL).Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if chunks != 2 || fts != 2 {
		t.Fatalf("replacement left stale rows: chunks=%d fts=%d", chunks, fts)
	}
	for _, old := range oldDocs {
		var seen int
		if err := conn.QueryRow(
			"SELECT count(*) FROM kb_chunks c JOIN kb_fts f ON f.doc_id=c.doc_id WHERE f.doc_id=? AND c.text=?",
			old.DocID, old.Text,
		).Scan(&seen); err != nil {
			t.Fatal(err)
		}
		if seen != 0 {
			t.Fatalf("old text survived replacement: %s %q", old.DocID, old.Text)
		}
	}
}

func TestReplaceIssueDocsRollsBackOnValidationError(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	oldDocs := backfillDocs(backfillIssueURL, 3, "old-")
	if _, err := store.IndexDocs(oldDocs); err != nil {
		t.Fatal(err)
	}
	bad := backfillDocs(backfillIssueURL, 2, "new-")
	bad[1].URL = "https://github.com/acme/app/issues/43"
	if _, err := store.ReplaceIssueDocs(backfillIssueURL, bad); !errors.Is(err, kb.ErrRowShape) {
		t.Fatalf("mismatched replacement should fail closed: %v", err)
	}
	conn, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var count int
	if err := conn.QueryRow("SELECT count(*) FROM kb_fts WHERE url=?", backfillIssueURL).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("validation failure changed existing rows: %d", count)
	}
}

func TestReplaceIssueDocsFailsClosedWhenVectorExists(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.IndexDocs(backfillDocs(backfillIssueURL, 1, "old-")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", kb.WriteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.VectorTableScript); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO kb_vectors(doc_id,model,vector,title,url,text,updated_at) VALUES(?,?,?,?,?,?,?)",
		"v1", "m1", []byte{1}, "t", backfillIssueURL, "text", "now"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReplaceIssueDocs(backfillIssueURL, backfillDocs(backfillIssueURL, 1, "new-")); err == nil ||
		!strings.Contains(err.Error(), "向量") {
		t.Fatalf("vector-bearing URL should fail closed: %v", err)
	}
}

func TestSelectIssueBackfillTargetsIsDeterministicAndReadOnly(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{
		"https://github.com/zeta/app/issues/9",
		"https://github.com/alpha/app/issues/2",
		backfillIssueURL,
	} {
		if _, err := store.IndexDocs(backfillDocs(url, 2, "x")); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	readDeps := kb.System(kb.SystemOptions{GateEnv: closeAllGates})
	targets, err := kb.SelectIssueBackfillTargets(readDeps, kb.IssueBackfillRequest{
		DBPath: dbPath, Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 || targets[0].URL != backfillIssueURL || targets[1].URL != "https://github.com/alpha/app/issues/2" {
		t.Fatalf("selection is not sorted/bounded: %+v", targets)
	}
	if targets[0].ChunkCount != 2 {
		t.Fatalf("chunk count missing: %+v", targets[0])
	}
}

func TestBackfillIssueCommentsDryRunMakesNoNetworkOrWriteCalls(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.IndexDocs(backfillDocs(backfillIssueURL, 2, "old-")); err != nil {
		t.Fatal(err)
	}
	store.Close()
	readDeps := kb.System(kb.SystemOptions{GateEnv: closeAllGates})
	ingest := kb.IngestSystem(kb.SystemOptions{GateEnv: closeAllGates})
	ingest.Deps = readDeps
	requests := 0
	ingest.HTTP = func(kb.HTTPGet) ([]byte, error) {
		requests++
		return nil, errors.New("dry run must not call HTTP")
	}
	report, err := kb.BackfillIssueComments(ingest, kb.IssueBackfillRequest{
		DBPath: dbPath, IssueURLs: []string{backfillIssueURL}, Limit: 1,
	}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !report.DryRun || report.Applied != 0 || requests != 0 {
		t.Fatalf("dry run side effects: report=%+v requests=%d", report, requests)
	}
}

func backfillIssueJSON(t *testing.T, commentCount int) []byte {
	t.Helper()
	return []byte(`{"html_url":` + pyjson.Quote(backfillIssueURL) +
		`,"title":"Compose error","body":` +
		pyjson.Quote(strings.Repeat("error ", 11)) +
		`,"comments":` + strconv.Itoa(commentCount) + `}`)
}

func backfillCommentsJSON(bodies ...string) []byte {
	items := make([]string, 0, len(bodies))
	for index, body := range bodies {
		items = append(items, `{"body":`+pyjson.Quote(body)+
			`,"html_url":`+pyjson.Quote(fmt.Sprintf(
			"https://github.com/acme/app/issues/42#issuecomment-%d", index+1))+
			`,"author_association":"MEMBER","created_at":"2026-12-21T00:00:00Z"}`)
	}
	return []byte("[" + strings.Join(items, ",") + "]")
}

func newBackfillDB(t *testing.T) (string, kb.IngestDeps) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.IndexDocs(backfillDocs(backfillIssueURL, 1, "old-")); err != nil {
		store.Close()
		t.Fatal(err)
	}
	store.Close()
	ingest := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	ingest.SQLite = deps.SQLite
	ingest.SQLiteWrite = deps.SQLiteWrite
	return dbPath, ingest
}

func TestBackfillIssueCommentsAppliesNewestCommentPage(t *testing.T) {
	dbPath, deps := newBackfillDB(t)
	requests := []kb.HTTPGet{}
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		requests = append(requests, req)
		switch {
		case req.URL == "https://api.github.com/repos/acme/app/issues/42":
			return backfillIssueJSON(t, 101), nil
		case strings.Contains(req.URL, "/issues/42/comments?"):
			return backfillCommentsJSON("newest evidence"), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	}

	report, err := kb.BackfillIssueComments(deps, kb.IssueBackfillRequest{
		DBPath: dbPath, IssueURLs: []string{backfillIssueURL}, Limit: 1,
	}, "secret-token", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 {
		t.Fatalf("successful backfill should make exactly two requests: %d", len(requests))
	}
	if requests[0].URL != "https://api.github.com/repos/acme/app/issues/42" {
		t.Fatalf("first request must fetch the Issue canvas: %q", requests[0].URL)
	}
	if requests[1].URL != "https://api.github.com/repos/acme/app/issues/42/comments?per_page=100&page=2" {
		t.Fatalf("backfill must request the last comment page: %q", requests[1].URL)
	}
	if report.Applied != 1 || report.Failed != 0 || len(report.Results) != 1 ||
		report.Results[0].HTTPAttempt != 2 || report.Results[0].NewChunks != 1 {
		t.Fatalf("unexpected backfill report: %+v", report)
	}

	conn, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var text string
	if err := conn.QueryRow("SELECT c.text FROM kb_chunks c JOIN kb_fts f ON f.doc_id=c.doc_id WHERE f.url=?",
		backfillIssueURL).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "newest evidence") || strings.Contains(text, "old-0") {
		t.Fatalf("backfill did not atomically replace Issue chunks: %q", text)
	}
}

func TestBackfillIssueCommentsRejectsMalformedPayloadsBeforeWrite(t *testing.T) {
	for name, response := range map[string]func(kb.HTTPGet) ([]byte, error){
		"issue object": func(kb.HTTPGet) ([]byte, error) { return []byte(`[]`), nil },
		"issue count": func(kb.HTTPGet) ([]byte, error) {
			return []byte(`{"html_url":"https://github.com/acme/app/issues/42","title":"Compose error","body":"error","comments":-1}`), nil
		},
		"comments object": func(req kb.HTTPGet) ([]byte, error) {
			if strings.Contains(req.URL, "/comments?") {
				return []byte(`{}`), nil
			}
			return backfillIssueJSON(t, 1), nil
		},
		"comment item": func(req kb.HTTPGet) ([]byte, error) {
			if strings.Contains(req.URL, "/comments?") {
				return []byte(`[1]`), nil
			}
			return backfillIssueJSON(t, 1), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath, deps := newBackfillDB(t)
			requests := 0
			deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
				requests++
				return response(req)
			}
			_, err := kb.BackfillIssueComments(deps, kb.IssueBackfillRequest{
				DBPath: dbPath, IssueURLs: []string{backfillIssueURL}, Limit: 1,
			}, "secret-token", true)
			if !errors.Is(err, kb.ErrIngestShape) {
				t.Fatalf("malformed payload should fail closed: %v", err)
			}
			var text string
			conn, openErr := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
			if openErr != nil {
				t.Fatal(openErr)
			}
			defer conn.Close()
			if queryErr := conn.QueryRow(
				"SELECT c.text FROM kb_chunks c JOIN kb_fts f ON f.doc_id=c.doc_id WHERE f.url=?",
				backfillIssueURL,
			).Scan(&text); queryErr != nil {
				t.Fatal(queryErr)
			}
			if text != "old-0" {
				t.Fatalf("malformed response changed the Issue: %q", text)
			}
		})
	}
}

func TestBackfillIssueCommentsGatesAndVectorsFailBeforeHTTP(t *testing.T) {
	for name, mutate := range map[string]func(*kb.IngestDeps, string){
		"token": func(deps *kb.IngestDeps, _ string) {},
		"network": func(deps *kb.IngestDeps, _ string) {
			deps.GateEnv = func(name string) string {
				if name == kb.EnvAllowNetwork {
					return ""
				}
				return "1"
			}
		},
		"write": func(deps *kb.IngestDeps, _ string) {
			deps.GateEnv = func(name string) string {
				if name == kb.EnvAllowWrite {
					return ""
				}
				return "1"
			}
		},
		"vectors": func(deps *kb.IngestDeps, dbPath string) {
			db, err := sql.Open("sqlite", kb.WriteDSN(dbPath))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(kb.VectorTableScript); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO kb_vectors(doc_id,model,vector,title,url,text,updated_at) VALUES(?,?,?,?,?,?,?)",
				"v1", "m1", []byte{1}, "t", backfillIssueURL, "text", "now"); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath, deps := newBackfillDB(t)
			mutate(&deps, dbPath)
			requests := 0
			deps.HTTP = func(kb.HTTPGet) ([]byte, error) {
				requests++
				return nil, errors.New("HTTP must not be called")
			}
			token := "secret-token"
			if name == "token" {
				token = ""
			}
			_, err := kb.BackfillIssueComments(deps, kb.IssueBackfillRequest{
				DBPath: dbPath, IssueURLs: []string{backfillIssueURL}, Limit: 1,
			}, token, true)
			if err == nil {
				t.Fatal("unsafe apply should fail closed")
			}
			if requests != 0 {
				t.Fatalf("safety failure happened after HTTP: %d", requests)
			}
		})
	}
}

func TestBackfillIssueCommentsDoesNotTouchSeenStateOrExceedHTTPBound(t *testing.T) {
	dbPath, deps := newBackfillDB(t)
	statePath := filepath.Join(filepath.Dir(dbPath), "fetch_state.db")
	seedDeps := deps
	seedDeps.DeferSeen = true
	seedDeps.Sleep = func(float64) {}
	seedDocs, _, err := kb.IngestGithub(
		seedDeps, []string{"acme/app"}, t.TempDir(), statePath, "", 30,
		func([]string, string, int) ([]*kb.IngestItem, []string, error) {
			return []*kb.IngestItem{{
				Repo: "acme/app", Number: 42, Title: "Compose error",
				Body: strings.Repeat("error ", 11), HTMLURL: backfillIssueURL,
			}}, nil, nil
		},
		"2026-12-21T00:00:00Z",
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := kb.CommitSeen(deps, statePath, seedDocs, "2026-12-21T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	requests := 0
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		requests++
		if requests > 2 {
			return nil, errors.New("HTTP attempt budget exceeded")
		}
		if strings.Contains(req.URL, "/comments?") {
			return backfillCommentsJSON("new evidence"), nil
		}
		return backfillIssueJSON(t, 1), nil
	}
	if _, err := kb.BackfillIssueComments(deps, kb.IssueBackfillRequest{
		DBPath: dbPath, IssueURLs: []string{backfillIssueURL}, Limit: 1,
	}, "secret-token", true); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("one selected Issue must be bounded to two HTTP attempts: %d", requests)
	}
	conn, err := deps.SQLite.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cursor, err := conn.Execute(kb.IngestSeenSelectSQL)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0]) != 1 ||
		rows[0][0] != backfillIssueURL {
		t.Fatalf("backfill must not add or replace kb_seen rows: %#v", rows)
	}
}

func TestBackfillIssueCommentsAllowMissingImportsAndCommitsSeen(t *testing.T) {
	dbPath, deps := newBackfillDB(t)
	statePath := filepath.Join(filepath.Dir(dbPath), "fetch_state.db")
	newURL := "https://github.com/acme/app/issues/99"
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		body := strings.ReplaceAll(
			string(backfillIssueJSON(t, 0)), backfillIssueURL, newURL)
		return []byte(body), nil
	}
	report, err := kb.BackfillIssueComments(deps, kb.IssueBackfillRequest{
		DBPath: dbPath, StatePath: statePath,
		IssueURLs: []string{newURL}, Repo: "acme/app", Limit: 1, AllowMissing: true,
	}, "secret-token", true)
	if err != nil {
		t.Fatal(err)
	}
	if report.Applied != 1 || len(report.Results) != 1 ||
		report.Results[0].Status != "imported" ||
		report.Results[0].OldChunks != 0 || report.Results[0].NewChunks == 0 {
		t.Fatalf("unexpected import report: %+v", report)
	}
	conn, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var chunks int
	if err := conn.QueryRow("SELECT count(*) FROM kb_fts WHERE url=?", newURL).Scan(&chunks); err != nil {
		t.Fatal(err)
	}
	if chunks == 0 {
		t.Fatal("new Issue was not indexed")
	}
	state, err := deps.SQLite.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	cursor, err := state.Execute(kb.IngestSeenSelectSQL)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0] != newURL {
		t.Fatalf("imported Issue must be committed to fetch state: %#v", rows)
	}
}

func TestSelectIssueBackfillTargetsAllowMissingStillRequiresExactRepo(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, kb.DBFileName)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	store, err := kb.OpenWriteStore(deps, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.IndexDocs(backfillDocs(backfillIssueURL, 1, "existing-")); err != nil {
		store.Close()
		t.Fatal(err)
	}
	store.Close()
	readDeps := kb.System(kb.SystemOptions{GateEnv: closeAllGates})
	target := "https://github.com/acme/app/issues/99"
	targets, err := kb.SelectIssueBackfillTargets(readDeps, kb.IssueBackfillRequest{
		DBPath: dbPath, IssueURLs: []string{target},
		Repo: "acme/app", Limit: 1, AllowMissing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].URL != target || targets[0].ChunkCount != 0 {
		t.Fatalf("missing target selection failed: %+v", targets)
	}
	for _, req := range []kb.IssueBackfillRequest{
		{DBPath: dbPath, IssueURLs: []string{target}, AllowMissing: true},
		{DBPath: dbPath, Repo: "acme/app", AllowMissing: true},
	} {
		if _, err := kb.SelectIssueBackfillTargets(readDeps, req); err == nil {
			t.Fatalf("unbounded allow-missing request should fail: %+v", req)
		}
	}
}
