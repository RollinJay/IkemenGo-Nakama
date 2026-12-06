package main

import (
	"slices"
	"sort"
	"strings"

	"gopkg.in/ini.v1"
)

// menuOrderEntry is one menu.itemname.<path> key of a screenpack menu
// ([Title Info], [Option Info], the pause menus and the like).
type menuOrderEntry struct {
	flat, base string   // path with "_" for "."; lowercased last name
	path       []string // the dotted names, the item's own last
	parents    []string // lowercased submenu names above the item
	depth      int      // number of names in the path
	disabled   bool     // empty value: hidden
	// The lowercased dotted path where the item ends up (moved into a
	// screenpack's own submenu, it is that submenu's). Unlike flat it
	// tells a submenu's items from item names with "_" in them: a hidden
	// resolution.1280x720 does not hide resolution.1280x720_960x720.
	dotted string
}

// dottedPath is e.dotted, or the dotted path it was collected under.
func (e menuOrderEntry) dottedPath() string {
	if e.dotted != "" {
		return e.dotted
	}
	return strings.ToLower(strings.Join(e.path, "."))
}

// collectMenuOrderEntries returns the keys of section sec (and its
// [<lang>.Section] overlay) that start with pref, in file order.
func collectMenuOrderEntries(file *ini.File, sec, pref string) (out []menuOrderEntry) {
	if file == nil || sec == "" {
		return
	}
	lp := strings.ToLower(pref)
	// Build effective entries per overlay semantics:
	// [Section] then [<lang>.Section] overwriting values/disabled flags.
	byFlat := map[string]menuOrderEntry{}
	var order []string

	addFrom := func(s *ini.Section) {
		if s == nil {
			return
		}
		for _, k := range s.Keys() {
			n := k.Name()
			if !strings.HasPrefix(strings.ToLower(n), lp) {
				continue
			}
			p := n[len(pref):]
			base := p
			var parents []string
			if i := strings.LastIndex(base, "."); i >= 0 {
				parents = strings.Split(strings.ToLower(base[:i]), ".")
				base = base[i+1:]
			}
			e := menuOrderEntry{
				flat:     strings.ReplaceAll(p, ".", "_"),
				base:     strings.ToLower(base),
				path:     strings.Split(p, "."),
				parents:  parents,
				depth:    strings.Count(p, ".") + 1,
				disabled: menuValueEmpty(k.Value()),
			}
			if _, ok := byFlat[e.flat]; !ok {
				order = append(order, e.flat)
			}
			byFlat[e.flat] = e
		}
	}

	for _, secName := range ResolveLangSectionNames(file, sec, SelectedLanguage()) {
		s, err := file.GetSection(secName)
		if err != nil || s == nil {
			continue
		}
		addFrom(s)
	}

	for _, flat := range order {
		out = append(out, byFlat[flat])
	}
	return
}

// menuItemOrder merges a screenpack's menu items (user) with the default
// ones (defs) into the flat keys the menu is built from, submenus before
// their items. The user's items come first, in their order; a default item
// is added after them unless the user has an item with the same last name
// (anywhere), hid that name, or hid a submenu it is in. A default item in a
// submenu that the user has under another path goes into the user's one:
// moved maps its new flat key to the default one, whose name it keeps.
func menuItemOrder(user, defs []menuOrderEntry) (final []string, moved map[string]string) {
	seenFlat := map[string]bool{}     // exact items we've added (e.g. "menuversus_back")
	seenBase := map[string]bool{}     // leafs seen among added items (e.g. "arcade", "survival")
	disabledFlat := map[string]bool{} // exact items disabled
	disabledPath := map[string]bool{} // their dotted paths (submenus whose items are hidden too)
	disabledBase := map[string]bool{} // leaf/suffix disabled via any user empty assignment
	moved = map[string]string{}

	// Pre-seed disabledFlat with user-disabled keys so descendant suppression works
	// even if children appear before the disabled parent key in INI ordering.
	enabledBase := map[string]bool{}
	userDisabledBase := map[string]bool{}
	for _, e := range user {
		if e.disabled {
			disabledFlat[e.flat] = true
			disabledPath[e.dottedPath()] = true
			userDisabledBase[e.base] = true
		} else {
			enabledBase[e.base] = true
		}
	}
	for b := range userDisabledBase {
		// Only treat the leaf as globally disabled if the non-empty value for the same leaf is not defined somewhere else.
		if !enabledBase[b] {
			disabledBase[b] = true
		}
	}

	// If a parent/submenu key is disabled, its descendants must be suppressed
	// too. By dotted path: in flat keys a hidden item 1280x720 would look
	// like the submenu of a bordered resolution 1280x720_960x720 next to it.
	isUnderDisabled := func(e menuOrderEntry) bool {
		d := e.dottedPath()
		for p := range disabledPath {
			if strings.HasPrefix(d, p+".") {
				return true
			}
		}
		return false
	}

	// Where the user's submenus are (submenu name -> flat path), so that the
	// defaults can be regrouped without splitting a screenpack's own
	// submenus (e.g. a default menugame.menuteam.menutag.<item> joins the
	// user's menugame.menutag).
	userPath := map[string]string{}
	userDotted := map[string]string{} // the same submenus' dotted paths
	for _, e := range user {
		if e.disabled {
			continue
		}
		for i, p := range e.parents {
			if _, ok := userPath[p]; !ok {
				userPath[p] = strings.Join(e.path[:i+1], "_")
				userDotted[p] = strings.ToLower(strings.Join(e.path[:i+1], "."))
			}
		}
		if _, ok := userPath[e.base]; !ok {
			userPath[e.base] = e.flat
			userDotted[e.base] = e.dottedPath()
		}
	}
	reparent := func(e menuOrderEntry) menuOrderEntry {
		for i := len(e.parents) - 1; i >= 0; i-- {
			up, ok := userPath[e.parents[i]]
			if !ok {
				continue
			}
			if !strings.EqualFold(up, strings.Join(e.path[:i+1], "_")) {
				flat := up + "_" + strings.Join(e.path[i+1:], "_")
				moved[flat] = e.flat
				e.flat = flat
				e.dotted = userDotted[e.parents[i]] + "." + strings.ToLower(strings.Join(e.path[i+1:], "."))
				e.depth = strings.Count(up, "_") + 1 + len(e.path) - (i + 1)
			}
			break
		}
		return e
	}

	depth := map[string]int{}
	process := func(arr []menuOrderEntry, isDefault bool) {
		for _, e := range arr {
			if e.disabled {
				disabledFlat[e.flat] = true
				disabledPath[e.dottedPath()] = true
				continue
			}
			if isDefault {
				if disabledFlat[e.flat] || isUnderDisabled(e) {
					continue
				}
				e = reparent(e)
				// If the user disabled this leaf via any suffix match, suppress default entries for it.
				if disabledBase[e.base] {
					continue
				}
				// Likewise for default entries inside a submenu the user hid
				// under another path (e.g. menugame.menutag hidden, while the
				// defaults have it in menugame.menuteam.menutag).
				if slices.ContainsFunc(e.parents, func(p string) bool { return disabledBase[p] }) {
					continue
				}
			}
			// If this key is disabled (directly) or is a descendant of a disabled submenu, skip it.
			if disabledFlat[e.flat] || isUnderDisabled(e) {
				continue
			}
			// Never include the same *exact* key twice (including spacers).
			if seenFlat[e.flat] {
				continue
			}
			// For defaults, suppress items whose leaf was already added from user entries (or earlier), but do not suppress back or spacer*
			if isDefault && e.base != "back" && !isMenuSpacerKey(e.base) && seenBase[e.base] {
				continue
			}
			seenFlat[e.flat] = true
			seenBase[e.base] = true
			depth[e.flat] = e.depth
			final = append(final, e.flat)
		}
	}

	process(user, false)
	process(defs, true)

	// Submenus before their items. Depth counts the dotted names, as an item
	// name can have "_" in it (a bordered resolution's 1280x720_960x720).
	sort.SliceStable(final, func(i, j int) bool {
		return depth[final[i]] < depth[final[j]]
	})
	for to := range moved {
		if !seenFlat[to] {
			delete(moved, to)
		}
	}
	return final, moved
}

// normalizeMenuValue returns a menu.itemname value without its quotes, and
// whether it is empty (the item hidden). Requires PreserveSurroundedQuote=true
// when loading INI files.
func normalizeMenuValue(v string) (string, bool) {
	raw := v
	if len(raw) >= 2 {
		if (raw[0] == '"' && raw[len(raw)-1] == '"') ||
			(raw[0] == '\'' && raw[len(raw)-1] == '\'') {
			inner := raw[1 : len(raw)-1]
			return inner, inner == ""
		}
	}
	trimmed := strings.TrimSpace(raw)
	return trimmed, trimmed == ""
}

func menuValueEmpty(v string) bool {
	_, empty := normalizeMenuValue(v)
	return empty
}

// isMenuSpacerKey reports whether name is spacer or spacer<digits>.
func isMenuSpacerKey(name string) bool {
	n := strings.ToLower(name)
	if !strings.HasPrefix(n, "spacer") {
		return false
	}
	for _, r := range n[len("spacer"):] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
