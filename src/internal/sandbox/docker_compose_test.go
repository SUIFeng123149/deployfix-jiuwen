package sandbox

import "testing"

func TestStandaloneDockerComposeUsesComposeTiers(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want int
	}{
		{"ps is read only", []string{"docker-compose", "ps"}, 0},
		{"config is read only", []string{"docker-compose", "config"}, 0},
		{"logs is read only", []string{"docker-compose", "logs"}, 0},
		{"version stays read only", []string{"docker-compose", "version"}, 0},
		{"build is project write", []string{"docker-compose", "build"}, 1},
		{"up is project write", []string{"docker-compose", "up", "-d"}, 1},
		{"down is project write", []string{"docker-compose", "down"}, 1},
		{"pull is project write", []string{"docker-compose", "pull"}, 1},
		{"run is project write", []string{"docker-compose", "run", "web"}, 1},
		{"exec is project write", []string{"docker-compose", "exec", "web", "ls"}, 1},
		{"rm is system write", []string{"docker-compose", "rm", "web"}, 2},
		{"restart is system write", []string{"docker-compose", "restart", "web"}, 2},
		{"stop is system write", []string{"docker-compose", "stop", "web"}, 2},
		{"kill is system write", []string{"docker-compose", "kill", "web"}, 2},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			analysis, err := AnalyzeCommand(
				AnalyzerDeps{Platform: func() string { return "linux" }},
				item.argv, nil)
			if err != nil {
				t.Fatalf("analyze %v: %v", item.argv, err)
			}
			if analysis.Tier != item.want {
				t.Errorf("%v tier = T%d (%s), want T%d",
					item.argv, analysis.Tier, analysis.Reason, item.want)
			}
		})
	}
}

func TestClassifyStandaloneDockerComposeMatchesDockerCompose(t *testing.T) {
	for _, argv := range [][]string{
		{"docker-compose", "ps"},
		{"docker-compose", "build"},
		{"docker-compose", "up", "-d"},
		{"docker-compose", "rm", "web"},
	} {
		gotTier, _, err := Classify(argv)
		if err != nil {
			t.Fatalf("classify %v: %v", argv, err)
		}
		canonical := append([]string{"docker", "compose"}, argv[1:]...)
		wantTier, _, err := Classify(canonical)
		if err != nil {
			t.Fatalf("classify %v: %v", canonical, err)
		}
		if gotTier != wantTier {
			t.Errorf("%v tier = T%d, canonical %v tier = T%d",
				argv, gotTier, canonical, wantTier)
		}
	}
}
