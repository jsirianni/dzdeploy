package deploy

import (
	"slices"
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
