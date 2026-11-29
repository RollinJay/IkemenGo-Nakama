package org.libsdl.app;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

// Tests GameFolder on a plain JDK (no Android, no JUnit):
//   third_party/ikemen-droid/tests/run-tests.sh
public class GameFolderTest {
    private static int failures;

    public static void main(String[] args) throws Exception {
        markerParsing();
        configParsing();
        jsonEdgeCases();
        scanAndChoose();
        if (failures > 0) {
            System.err.println(failures + " check(s) failed");
            System.exit(1);
        }
        System.out.println("GameFolderTest: all checks passed");
    }

    static void check(boolean ok, String what) {
        if (!ok) {
            failures++;
            System.err.println("FAIL: " + what);
        }
    }

    static void markerParsing() {
        GameFolder.Marker m = GameFolder.Marker.parse(
                "{\"id\":\"hdbz\",\"name\":\"Hyper DBZ\",\"build\":\"HDBZNakama2\"}");
        check(m != null && m.id.equals("hdbz") && m.name.equals("Hyper DBZ")
                && m.build.equals("HDBZNakama2"), "full marker");
        m = GameFolder.Marker.parse("\uFEFF {\n \"id\" : \"my-game.v2_x\" }\n");
        check(m != null && m.id.equals("my-game.v2_x") && m.name == null && m.build == null,
                "BOM, spaces, id only");
        m = GameFolder.Marker.parse("{\"id\":\"hdbz\",\"extra\":{\"a\":[1,2.5,-3e2,true,false,null]},\"name\":\"\\u0048i\\n\"}");
        check(m != null && m.name.equals("Hi"), "unknown nested fields skipped, escapes, name trimmed");
        check(GameFolder.Marker.parse("{\"name\":\"x\"}") == null, "no id");
        check(GameFolder.Marker.parse("{\"id\":\"\"}") == null, "empty id");
        check(GameFolder.Marker.parse("{\"id\":\"has space\"}") == null, "id with space");
        check(GameFolder.Marker.parse("{\"id\":\"../x\"}") == null, "id with slash");
        check(GameFolder.Marker.parse("{\"id\":5}") == null, "number id");
        check(GameFolder.Marker.parse("[\"hdbz\"]") == null, "array, not object");
        check(GameFolder.Marker.parse("{\"id\":\"hdbz\"") == null, "unterminated object");
        check(GameFolder.Marker.parse("{\"id\":\"hdbz\"} x") == null, "trailing junk");
        check(GameFolder.Marker.parse("{\"id\":\"hdbz\",}") == null, "trailing comma");
        check(GameFolder.Marker.parse("") == null, "empty file");
        check(GameFolder.Marker.parse(null) == null, "null");
    }

    static void configParsing() {
        GameFolder.Config c = GameFolder.Config.parse(
                "{\"id\":\"hdbz\",\"build\":\"HDBZNakama2\",\"folders\":[\"HDBZNakama2\",\"../bad\",\"a/b\",7,\"HDBZ\"]}");
        check("hdbz".equals(c.id) && "HDBZNakama2".equals(c.build), "config id and build");
        check(c.folders.equals(Arrays.asList("HDBZNakama2", "HDBZ")), "config folders keep plain names only");
        c = GameFolder.Config.parse("not json");
        check(c == GameFolder.Config.NONE, "bad config is NONE");
        c = GameFolder.Config.parse("{\"id\":\"bad id\"}");
        check(c.id == null, "bad config id ignored");
    }

    static void jsonEdgeCases() {
        StringBuilder deep = new StringBuilder("{\"id\":\"x\",\"d\":");
        for (int i = 0; i < 100; i++) deep.append('[');
        for (int i = 0; i < 100; i++) deep.append(']');
        deep.append('}');
        check(GameFolder.Marker.parse(deep.toString()) == null, "too deep is rejected, not a crash");
        check(GameFolder.Marker.parse("{\"id\":\"x\",\"n\":-}") == null, "bad number");
        check(GameFolder.Marker.parse("{\"id\":\"x\",\"s\":\"\\q\"}") == null, "bad escape");
        check(GameFolder.Marker.parse("{\"id\":\"x\",\"s\":\"a\nb\"}") == null, "raw newline in string");
        check(GameFolder.Marker.parse("{\"id\":\"x\",\"b\":tru}") == null, "bad word");
    }

    static void scanAndChoose() throws IOException {
        File root = Files.createTempDirectory("gamefolder").toFile();
        try {
            File storage = mkdir(root, "storage");
            File download = mkdir(storage, "Download");
            File documents = mkdir(storage, "Documents");
            File app = mkdir(storage, "Android/data/org.ikemen_engine.ikemen_go/files");
            mkdir(storage, "Music");
            mkdir(storage, ".hidden");

            List<File> places = Arrays.asList(storage, download, documents, app, new File(root, "missing"));
            List<Boolean> self = Arrays.asList(false, false, false, true, false);

            // Nothing marked: nothing found.
            GameFolder.Result r = GameFolder.find(places, self, GameFolder.Config.NONE, null);
            check(r.dir == null && r.found.isEmpty(), "nothing found in empty storage");

            // One marked folder, in Download: found.
            File n2 = mkdir(download, "HDBZNakama2");
            write(new File(n2, GameFolder.MARKER), "{\"id\":\"hdbz\",\"build\":\"HDBZNakama2\"}");
            r = GameFolder.find(places, self, GameFolder.Config.NONE, null);
            check(n2.equals(r.dir), "one marked folder in Download is used");

            // A broken marker and a hidden marked folder don't count.
            File broken = mkdir(storage, "Broken");
            write(new File(broken, GameFolder.MARKER), "{id: hdbz}");
            File hidden = mkdir(storage, ".hidden/Inner");
            write(new File(storage, ".hidden/" + GameFolder.MARKER), "{\"id\":\"hdbz\"}");
            r = GameFolder.find(places, self, GameFolder.Config.NONE, null);
            check(n2.equals(r.dir) && r.found.size() == 1, "broken and hidden markers ignored");

            // A second game: ambiguous without a config, chosen with one.
            File other = mkdir(documents, "OtherGame");
            write(new File(other, GameFolder.MARKER), "{\"id\":\"other\"}");
            r = GameFolder.find(places, self, GameFolder.Config.NONE, null);
            check(r.dir == null && r.found.size() == 2, "two games without config: ask the player");
            GameFolder.Config hdbz = GameFolder.Config.parse("{\"id\":\"hdbz\"}");
            r = GameFolder.find(places, self, hdbz, null);
            check(n2.equals(r.dir), "config id picks the game");
            GameFolder.Config none = GameFolder.Config.parse("{\"id\":\"nope\"}");
            r = GameFolder.find(places, self, none, null);
            check(r.dir == null, "config id matching nothing finds nothing");

            // Two builds of one game: build, then scripts, then folder order.
            File n1 = mkdir(storage, "HDBZNakama1");
            write(new File(n1, GameFolder.MARKER), "{\"id\":\"hdbz\",\"build\":\"HDBZNakama1\"}");
            r = GameFolder.find(places, self, hdbz, null);
            check(r.dir == null, "two hdbz builds, no tie-breaker: ask");
            GameFolder.Config want2 = GameFolder.Config.parse("{\"id\":\"hdbz\",\"build\":\"HDBZNakama2\"}");
            r = GameFolder.find(places, self, want2, null);
            check(n2.equals(r.dir), "config build picks the build");
            GameFolder.Config want3 = GameFolder.Config.parse("{\"id\":\"hdbz\",\"build\":\"HDBZNakama3\"}");
            r = GameFolder.find(places, self, want3, null);
            check(r.dir == null, "config build matching none is skipped (still two)");
            r = GameFolder.find(places, self, hdbz, dir -> dir.equals(n1));
            check(n1.equals(r.dir), "scripts matching the app pick the folder");
            r = GameFolder.find(places, self, hdbz, dir -> true);
            check(r.dir == null, "scripts matching both don't decide");
            GameFolder.Config order = GameFolder.Config.parse(
                    "{\"id\":\"hdbz\",\"folders\":[\"hdbznakama2\",\"HDBZNakama1\"]}");
            r = GameFolder.find(places, self, order, null);
            check(n2.equals(r.dir), "config folder order decides, any case");

            // A folder the config names, without a marker, needs a data folder.
            delete(n1);
            delete(n2);
            File legacy = mkdir(storage, "HDBZ");
            GameFolder.Config named = GameFolder.Config.parse("{\"id\":\"hdbz\",\"folders\":[\"HDBZ\"]}");
            r = GameFolder.find(places, self, named, null);
            check(r.dir == null, "named folder without data/ ignored");
            mkdir(legacy, "data");
            r = GameFolder.find(places, self, named, null);
            check(legacy.equals(r.dir), "named folder with data/ used");
            r = GameFolder.find(places, self, GameFolder.Config.NONE, null);
            check(r.dir == null || !legacy.equals(r.dir), "unnamed, unmarked folder never used");

            // The app's own folder counts itself, and the same folder twice
            // (two places) is one candidate.
            delete(legacy);
            delete(other);
            write(new File(app, GameFolder.MARKER), "{\"id\":\"hdbz\"}");
            List<File> twice = new ArrayList<>(places);
            List<Boolean> twiceSelf = new ArrayList<>(self);
            twice.add(app);
            twiceSelf.add(true);
            r = GameFolder.find(twice, twiceSelf, GameFolder.Config.NONE, null);
            check(app.equals(r.dir) && r.found.size() == 1, "app folder itself, counted once");

            // Depth: a zip unpacked in Download (two or three down) is found,
            // four down isn't, and nothing inside a game folder is.
            new File(app, GameFolder.MARKER).delete();
            File unzipped = mkdir(download, "HDBZNakama2-Android/HDBZNakama2");
            write(new File(unzipped, GameFolder.MARKER), "{\"id\":\"hdbz\"}");
            File inner = mkdir(unzipped, "chars/Goku");
            write(new File(inner, GameFolder.MARKER), "{\"id\":\"hdbz\"}");
            File tooDeep = mkdir(documents, "a/b/c/Game");
            write(new File(tooDeep, GameFolder.MARKER), "{\"id\":\"hdbz\"}");
            File three = mkdir(documents, "x/y/Game3");
            write(new File(three, GameFolder.MARKER), "{\"id\":\"other3\"}");
            r = GameFolder.find(places, self, hdbz, null);
            check(unzipped.equals(r.dir), "unzipped folder two down is used");
            List<GameFolder.Candidate> all = GameFolder.scan(places, self, GameFolder.Config.NONE);
            check(all.size() == 2, "two down and three down found, four down and inner not: " + GameFolder.describe(all));
            delete(new File(download, "HDBZNakama2-Android"));
            delete(new File(documents, "a"));
            delete(new File(documents, "x"));

            // Order of the found list: places in order, then names.
            File b = mkdir(storage, "B");
            File a = mkdir(storage, "A");
            File d = mkdir(download, "D");
            for (File f : new File[] {a, b, d}) write(new File(f, GameFolder.MARKER), "{\"id\":\"g\"}");
            List<GameFolder.Candidate> found = GameFolder.scan(places, self, GameFolder.Config.NONE);
            List<String> names = new ArrayList<>();
            for (GameFolder.Candidate c : found) names.add(c.dir.getName());
            check(names.equals(Arrays.asList("A", "B", "D")), "scan order " + names);
            Set<String> desc = new HashSet<>(Arrays.asList(GameFolder.describe(found).split("; ")));
            check(desc.size() == 3, "describe lists each");
            check(GameFolder.describe(new ArrayList<GameFolder.Candidate>()).equals("none"), "describe none");
            delete(a);
            delete(b);
            delete(d);

            // A storage root with more folders than one place's budget (a big
            // music collection) still leaves Download's search its own.
            File music = new File(storage, "Music");
            for (int i = 0; i < GameFolder.MAX_FOLDERS + 50; i++) mkdir(music, "album" + i);
            File deep = mkdir(download, "HDBZNakama2-Android/unzipped/HDBZNakama2");
            write(new File(deep, GameFolder.MARKER), "{\"id\":\"hdbz\"}");
            r = GameFolder.find(places, self, GameFolder.Config.NONE, null);
            check(deep.equals(r.dir), "a full storage root doesn't use up Download's search");
            check(GameFolder.Marker.parse("﻿{\"id\":\"bom\"}") != null, "a marker saved with a BOM reads");
        } finally {
            delete(root);
        }
    }

    static File mkdir(File parent, String path) {
        File f = new File(parent, path);
        f.mkdirs();
        return f;
    }

    static void write(File f, String text) throws IOException {
        try (FileOutputStream out = new FileOutputStream(f)) {
            out.write(text.getBytes(StandardCharsets.UTF_8));
        }
    }

    static void delete(File f) {
        File[] children = f.listFiles();
        if (children != null) for (File c : children) delete(c);
        f.delete();
    }
}
