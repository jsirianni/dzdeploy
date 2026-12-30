package deploy

import (
	"context"
	"path"
	"slices"
	"strings"
	"testing"
)

func TestServerOnlyMods(t *testing.T) {
	target, err := TargetFor("nasdara")
	if err != nil {
		t.Fatal(err)
	}
	game := &NativeGame{}
	before := game.launchArgs(target)
	target.ServerMods = []Mod{{"3866575346", "@DSGAdmin"}, {"123", "@Second"}}
	if err = target.Validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(game.launchArgs(target), append(before, "-serverMod=@DSGAdmin;@Second")) {
		t.Fatal("existing arguments changed")
	}
	if !slices.Equal(target.workshopMods(), append(slices.Clone(target.Mods), target.ServerMods...)) {
		t.Fatal("missing workshop items")
	}
	for _, bad := range []Mod{{target.Mods[0].ID, "@Other"}, {"567", "@cf"}, {"456", "@bad;@other"}} {
		target.ServerMods = []Mod{bad}
		if target.Validate() == nil {
			t.Error("accepted conflicting or unsafe server mod")
		}
	}
}

func TestIncompleteServerAddonPreservesInstall(t *testing.T) {
	source, dest := t.TempDir(), t.TempDir()
	const addon = "Addons/Admin.PBO"
	writeTest(t, dest, addon, "previous")
	for _, emptyFile := range []string{"", "meta.cpp", addon} {
		if emptyFile != "" {
			writeTest(t, source, emptyFile, "")
		}
		if installWorkshopMod(context.Background(), source, dest, true) == nil || readTest(t, dest, addon) != "previous" {
			t.Fatal("incomplete workshop item replaced server mod")
		}
	}
	writeTest(t, source, addon, "replacement")
	if err := installWorkshopMod(context.Background(), source, dest, true); err != nil {
		t.Fatal(err)
	}
	if err := checkServerAddon(dest); err != nil || readTest(t, dest, addon) != "replacement" {
		t.Fatal("missing replacement", err)
	}
	game := &NativeGame{}
	game.Config.InstallDir = t.TempDir()
	target, err := TargetFor("nasdara")
	if err != nil {
		t.Fatal(err)
	}
	target.ServerMods = []Mod{{"3866575346", "@DSGAdmin"}}
	writeTest(t, game.Config.InstallDir, path.Join("mpmissions", target.Mission, "db", "types.xml"), "<types/>")
	writeTest(t, game.Config.InstallDir, "@DSGAdmin/addons/empty.pbo", "")
	if _, _, err = game.Launch(target); err == nil || !strings.Contains(err.Error(), "launch @DSGAdmin") {
		t.Fatal("launch did not reject incomplete addon", err)
	}
}
