package org.libsdl.app;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

// Finds the game folder on its own, so that the player needn't pick it.
//
// A game folder says what it is with a small file at its root,
// ikemen-game.json (MARKER):
//
//   {"id": "hdbz", "name": "Hyper DBZ", "build": "HDBZNakama2"}
//
//   id     required: a short name for the game; letters, digits, '.', '_', '-'
//   name   optional: the game's name, for people and logs
//   build  optional: which release of the game this folder holds
//
// The app can also carry a default, assets/game-folder.json (Config):
//
//   {"id": "hdbz", "build": "HDBZNakama2", "folders": ["HDBZNakama2"]}
//
//   id       only folders whose marker has this id are the game's
//   build    of those, prefer the ones whose marker has this build
//   folders  folder names to accept even without a marker (they need a data
//            folder), and the order to prefer them in
//
// Every field is optional; without the file any marked folder will do.
//
// SDLActivity looks in a few places (the storage's root, Download, Documents,
// the app's own folder), up to three folders down. choose() then
// narrows them down, and the game starts in the folder left when exactly one is
// left. None, or several it can't tell apart, and the player picks one.
//
// Nothing here uses Android, so the tests run on a plain JDK
// (tests/run-tests.sh). It sticks to what Android 5 has.
final class GameFolder {
    static final String MARKER = "ikemen-game.json";
    static final String CONFIG_ASSET = "game-folder.json";
    // A marker or config bigger than this isn't one.
    private static final int MAX_JSON = 64 * 1024;

    private GameFolder() {}

    static final class Marker {
        final String id, name, build;

        Marker(String id, String name, String build) {
            this.id = id;
            this.name = name;
            this.build = build;
        }

        // null unless json is an object whose "id" is a valid id.
        static Marker parse(String json) {
            Map<String, Object> o = Json.object(json);
            if (o == null) return null;
            String id = string(o, "id");
            if (!validId(id)) return null;
            return new Marker(id, string(o, "name"), string(o, "build"));
        }
    }

    static final class Config {
        static final Config NONE = new Config(null, null, new ArrayList<String>());
        final String id, build;
        final List<String> folders;

        Config(String id, String build, List<String> folders) {
            this.id = id;
            this.build = build;
            this.folders = folders;
        }

        // A bad or missing file is no config (NONE), not an error: the app
        // still finds marked folders.
        static Config parse(String json) {
            Map<String, Object> o = Json.object(json);
            if (o == null) return NONE;
            String id = string(o, "id");
            List<String> folders = new ArrayList<>();
            Object f = o.get("folders");
            if (f instanceof List) {
                for (Object name : (List<?>) f) {
                    if (name instanceof String && validFolderName((String) name)) {
                        folders.add((String) name);
                    }
                }
            }
            return new Config(validId(id) ? id : null, string(o, "build"), folders);
        }
    }

    static final class Candidate {
        final File dir;
        final Marker marker; // null for a folder the config names, unmarked

        Candidate(File dir, Marker marker) {
            this.dir = dir;
            this.marker = marker;
        }

        @Override
        public String toString() {
            return dir.getPath() + (marker == null ? " (named)" : " (" + marker.id
                    + (marker.build == null ? "" : ", " + marker.build) + ")");
        }
    }

    // Whether a folder's external/script equals the app's.
    interface ScriptCheck {
        boolean matches(File dir);
    }

    static final class Result {
        final File dir;              // the game folder, or null
        final List<Candidate> found; // everything that looked like one

        Result(File dir, List<Candidate> found) {
            this.dir = dir;
            this.found = found;
        }
    }

    static boolean validId(String id) {
        if (id == null || id.isEmpty() || id.length() > 64) return false;
        for (int i = 0; i < id.length(); i++) {
            char c = id.charAt(i);
            boolean ok = (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
                    || c == '.' || c == '_' || c == '-';
            if (!ok) return false;
        }
        return true;
    }

    // A plain folder name: no separators, not "." or "..".
    static boolean validFolderName(String name) {
        return name != null && !name.isEmpty() && name.length() <= 255
                && name.indexOf('/') < 0 && name.indexOf('\\') < 0
                && !name.equals(".") && !name.equals("..");
    }

    // The marker in dir, or null.
    static Marker readMarker(File dir) {
        File f = new File(dir, MARKER);
        if (!f.isFile() || f.length() > MAX_JSON) return null;
        try (InputStream in = new FileInputStream(f)) {
            return Marker.parse(readAll(in));
        } catch (IOException | RuntimeException e) {
            return null;
        }
    }

    static String readAll(InputStream in) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[4096];
        int n;
        while ((n = in.read(buf)) > 0) {
            out.write(buf, 0, n);
            if (out.size() > MAX_JSON) throw new IOException("too big");
        }
        return out.toString("UTF-8");
    }

    // How far below each place a game folder may be: Download/<zip's folder>/
    // <unzipper's folder>/HDBZNakama2 is three down. And how many folders the
    // search looks at in each place, at most: each place has its own, so a
    // storage root full of folders (music albums, photos) can't use it up
    // before Download and the app's folder are searched.
    static final int MAX_DEPTH = 3;
    static final int MAX_FOLDERS = 4000;

    // The game folders in these places: the folders below each place, up to
    // MAX_DEPTH down, and the place itself where self is true. A folder counts
    // when its marker reads, or when the config names it and it has a data
    // folder; the folders inside a game folder aren't searched. Hidden folders
    // and Android/ are skipped. Each folder appears once, in the order of
    // places, then by name, depth first.
    static List<Candidate> scan(List<File> places, List<Boolean> self, Config cfg) {
        List<Candidate> out = new ArrayList<>();
        Set<String> seen = new HashSet<>();
        for (int i = 0; i < places.size(); i++) {
            File place = places.get(i);
            if (place == null || !place.isDirectory()) continue;
            if (i < self.size() && self.get(i) && consider(place, cfg, seen, out)) continue;
            walk(place, 1, cfg, seen, out, new int[] {MAX_FOLDERS});
        }
        return out;
    }

    private static void walk(File dir, int depth, Config cfg, Set<String> seen, List<Candidate> out, int[] budget) {
        if (depth > MAX_DEPTH) return;
        File[] children = dir.listFiles();
        if (children == null) return;
        java.util.Arrays.sort(children);
        for (File child : children) {
            String name = child.getName();
            if (name.startsWith(".") || name.equals("Android")) continue;
            if (!child.isDirectory()) continue;
            if (--budget[0] < 0) return;
            if (!consider(child, cfg, seen, out)) walk(child, depth + 1, cfg, seen, out, budget);
        }
    }

    // Adds dir if it's a game folder not yet found. True if it's a game folder.
    private static boolean consider(File dir, Config cfg, Set<String> seen, List<Candidate> out) {
        Marker m = readMarker(dir);
        if (m == null && !(named(cfg, dir.getName()) && new File(dir, "data").isDirectory())) {
            return false;
        }
        String key;
        try {
            key = dir.getCanonicalPath();
        } catch (IOException e) {
            key = dir.getAbsolutePath();
        }
        if (seen.add(key)) out.add(new Candidate(dir, m));
        return true;
    }

    private static boolean named(Config cfg, String name) {
        return rank(cfg, name) < Integer.MAX_VALUE;
    }

    // Where the config's folders list a name (any case), or MAX_VALUE.
    private static int rank(Config cfg, String name) {
        for (int i = 0; i < cfg.folders.size(); i++) {
            if (cfg.folders.get(i).equalsIgnoreCase(name)) return i;
        }
        return Integer.MAX_VALUE;
    }

    // Narrows the candidates down to the game folder: the config's id, then its
    // build, then the folders whose scripts equal the app's (scripts may be
    // null), then the config's order of folder names. Each step that would
    // leave none is skipped, except the id. Returns the one folder left, or null
    // when none or several are.
    static File choose(List<Candidate> found, Config cfg, ScriptCheck scripts) {
        List<Candidate> left = new ArrayList<>();
        for (Candidate c : found) {
            if (cfg.id == null || c.marker == null || cfg.id.equalsIgnoreCase(c.marker.id)) {
                left.add(c);
            }
        }
        if (left.size() > 1 && cfg.build != null) {
            List<Candidate> same = new ArrayList<>();
            for (Candidate c : left) {
                if (c.marker != null && cfg.build.equals(c.marker.build)) same.add(c);
            }
            if (!same.isEmpty()) left = same;
        }
        if (left.size() > 1 && scripts != null) {
            List<Candidate> match = new ArrayList<>();
            for (Candidate c : left) {
                if (scripts.matches(c.dir)) match.add(c);
            }
            if (!match.isEmpty()) left = match;
        }
        if (left.size() > 1 && !cfg.folders.isEmpty()) {
            int best = Integer.MAX_VALUE;
            for (Candidate c : left) best = Math.min(best, rank(cfg, c.dir.getName()));
            if (best < Integer.MAX_VALUE) {
                List<Candidate> first = new ArrayList<>();
                for (Candidate c : left) {
                    if (rank(cfg, c.dir.getName()) == best) first.add(c);
                }
                left = first;
            }
        }
        return left.size() == 1 ? left.get(0).dir : null;
    }

    static Result find(List<File> places, List<Boolean> self, Config cfg, ScriptCheck scripts) {
        List<Candidate> found = scan(places, self, cfg);
        return new Result(choose(found, cfg, scripts), found);
    }

    private static String string(Map<String, Object> o, String key) {
        Object v = o.get(key);
        if (!(v instanceof String)) return null;
        String s = ((String) v).trim();
        return s.isEmpty() ? null : s;
    }

    // Just enough JSON for these two files: objects, arrays, strings, numbers
    // (as Double), true, false and null. Returns null for anything that isn't
    // one whole valid object.
    static final class Json {
        private final String s;
        private int i;

        private Json(String s) {
            this.s = s;
        }

        @SuppressWarnings("unchecked")
        static Map<String, Object> object(String text) {
            if (text == null) return null;
            if (text.startsWith("\uFEFF")) text = text.substring(1);
            Json p = new Json(text);
            try {
                p.space();
                Object v = p.value(0);
                p.space();
                if (p.i != p.s.length() || !(v instanceof Map)) return null;
                return (Map<String, Object>) v;
            } catch (IllegalArgumentException | IndexOutOfBoundsException e) {
                return null;
            }
        }

        private Object value(int depth) {
            if (depth > 32) throw new IllegalArgumentException("too deep");
            char c = s.charAt(i);
            switch (c) {
                case '{': {
                    i++;
                    Map<String, Object> m = new HashMap<>();
                    space();
                    if (s.charAt(i) == '}') { i++; return m; }
                    while (true) {
                        space();
                        if (s.charAt(i) != '"') throw new IllegalArgumentException("key");
                        String k = str();
                        space();
                        expect(':');
                        space();
                        m.put(k, value(depth + 1));
                        space();
                        if (s.charAt(i) == ',') { i++; continue; }
                        expect('}');
                        return m;
                    }
                }
                case '[': {
                    i++;
                    List<Object> l = new ArrayList<>();
                    space();
                    if (s.charAt(i) == ']') { i++; return l; }
                    while (true) {
                        space();
                        l.add(value(depth + 1));
                        space();
                        if (s.charAt(i) == ',') { i++; continue; }
                        expect(']');
                        return l;
                    }
                }
                case '"':
                    return str();
                case 't': word("true"); return Boolean.TRUE;
                case 'f': word("false"); return Boolean.FALSE;
                case 'n': word("null"); return null;
                default:
                    return number();
            }
        }

        private String str() {
            expect('"');
            StringBuilder b = new StringBuilder();
            while (true) {
                char c = s.charAt(i++);
                if (c == '"') return b.toString();
                if (c < 0x20) throw new IllegalArgumentException("control character");
                if (c != '\\') { b.append(c); continue; }
                char e = s.charAt(i++);
                switch (e) {
                    case '"': b.append('"'); break;
                    case '\\': b.append('\\'); break;
                    case '/': b.append('/'); break;
                    case 'b': b.append('\b'); break;
                    case 'f': b.append('\f'); break;
                    case 'n': b.append('\n'); break;
                    case 'r': b.append('\r'); break;
                    case 't': b.append('\t'); break;
                    case 'u':
                        b.append((char) Integer.parseInt(s.substring(i, i + 4), 16));
                        i += 4;
                        break;
                    default: throw new IllegalArgumentException("escape");
                }
            }
        }

        private Double number() {
            int start = i;
            while (i < s.length() && "0123456789.eE+-".indexOf(s.charAt(i)) >= 0) i++;
            try {
                return Double.valueOf(s.substring(start, i));
            } catch (NumberFormatException e) {
                throw new IllegalArgumentException("number");
            }
        }

        private void word(String w) {
            if (!s.startsWith(w, i)) throw new IllegalArgumentException(w);
            i += w.length();
        }

        private void expect(char c) {
            if (s.charAt(i) != c) throw new IllegalArgumentException(String.valueOf(c));
            i++;
        }

        private void space() {
            while (i < s.length()) {
                char c = s.charAt(i);
                if (c != ' ' && c != '\t' && c != '\n' && c != '\r') break;
                i++;
            }
        }
    }

    static String describe(List<Candidate> found) {
        StringBuilder b = new StringBuilder();
        for (Candidate c : found) {
            if (b.length() > 0) b.append("; ");
            b.append(c);
        }
        return b.length() == 0 ? "none" : b.toString();
    }
}
