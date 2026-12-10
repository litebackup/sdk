//! The README's first example, as the README has it, built against this
//! crate and run against the fake daemon. The test reads the README's first
//! TOML block, its dependencies, and its first Rust block, the program, when
//! it runs, so what the README says is what runs.
#![allow(clippy::expect_used, clippy::unwrap_used, reason = "tests assert with expect")]

mod support;

use std::path::{Path, PathBuf};

use serde_json::json;
use support::{Answer, FakeDaemon};

/// The text of the README's first fenced block in `language`.
fn readme_block(readme: &str, language: &str) -> String {
    let fence = format!("```{language}\n");
    let start = readme.find(&fence).unwrap_or_else(|| panic!("the README has no {language} block")) + fence.len();
    let end = start + readme[start..].find("```").expect("the end of the block");
    readme[start..end].to_owned()
}

/// The README's dependencies with `litebackup` taken from this crate's
/// directory, at the version the README names.
fn dependencies(readme: &str) -> String {
    let manifest_directory = env!("CARGO_MANIFEST_DIR");
    let mut found = false;
    let lines: Vec<String> = readme_block(readme, "toml")
        .lines()
        .map(|line| {
            let Some(version) = line.strip_prefix("litebackup = ") else {
                return line.to_owned();
            };
            found = true;
            format!("litebackup = {{ version = {version}, path = {manifest_directory:?} }}")
        })
        .collect();
    assert!(found, "the README's first TOML block does not add litebackup");
    lines.join("\n")
}

/// A Cargo project in the test's own build directory holding the README's
/// example, built offline with the dependencies this crate's tests use.
async fn built_example(readme: &str) -> PathBuf {
    let project = Path::new(env!("CARGO_TARGET_TMPDIR")).join("readme-example");
    std::fs::create_dir_all(project.join("src")).expect("the example's directory");
    let manifest = format!(
        "[package]\nname = \"readme-example\"\nversion = \"0.0.0\"\nedition = \"2024\"\npublish = false\n\n\
         [workspace]\n\n{}\n",
        dependencies(readme)
    );
    std::fs::write(project.join("Cargo.toml"), manifest).expect("the example's manifest");
    std::fs::write(project.join("src/main.rs"), readme_block(readme, "rust")).expect("the example's source");
    if !project.join("Cargo.lock").exists() {
        let lockfile = Path::new(env!("CARGO_MANIFEST_DIR")).join("Cargo.lock");
        std::fs::copy(lockfile, project.join("Cargo.lock")).expect("the crate's lockfile");
    }
    let cargo = std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into());
    let built = tokio::process::Command::new(cargo)
        .args(["build", "--offline", "--quiet", "--manifest-path"])
        .arg(project.join("Cargo.toml"))
        // Its own build directory: the one running this test is locked.
        .env("CARGO_TARGET_DIR", project.join("target"))
        .output()
        .await
        .expect("cargo builds the example");
    assert!(built.status.success(), "the README's example does not build:\n{}", String::from_utf8_lossy(&built.stderr));
    project.join("target/debug/readme-example")
}

#[tokio::test]
async fn the_readme_example_runs() {
    let readme = std::fs::read_to_string(Path::new(env!("CARGO_MANIFEST_DIR")).join("README.md")).expect("README.md");
    let example = built_example(&readme).await;
    let rule = json!({
        "id": "01a1-rule", "path": "/work/data/app.sqlite", "name": "app.sqlite", "name_prefix": "", "watch": "inotify",
        "maximum_local_databases": 0, "offload_durability": "server", "offload_rollback_journal": false,
        "failover": false
    });
    // The example connects to the default session's socket, where the fake
    // daemon listens, so it launches nothing.
    let directory = tempfile::tempdir().expect("a temporary directory");
    let runtime = directory.path().join("runtime");
    let daemon = FakeDaemon::start_on(
        &runtime.join("litebackup/default/client.sock"),
        vec![Answer::json("/v1/backup-rules/start", &rule)],
    );
    let ran = tokio::process::Command::new(&example)
        .env_clear()
        .env("XDG_RUNTIME_DIR", &runtime)
        .env("HOME", directory.path())
        .current_dir(directory.path())
        .output()
        .await
        .expect("the example runs");
    assert!(ran.status.success(), "the README's example failed:\n{}", String::from_utf8_lossy(&ran.stderr));
    assert_eq!(String::from_utf8_lossy(&ran.stdout), "01a1-rule app.sqlite\n");
    let requests = daemon.requests();
    assert_eq!(requests.len(), 1, "{requests:?}");
    assert_eq!(requests[0].path, "/v1/backup-rules/start");
    let source = directory.path().join("data/app.sqlite");
    assert_eq!(requests[0].body["path"], json!(source.to_str().expect("a UTF-8 path")));
}
