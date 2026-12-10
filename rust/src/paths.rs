//! Session names and sockets, resolved exactly as the `litebackup` command does.

use std::os::unix::fs::{DirBuilderExt, MetadataExt};
use std::path::{Path, PathBuf};

use crate::environment::Environment;
use crate::error::{Error, Result};

/// Records a `litebackup install service` install; root and the service's
/// user use its socket.
const SYSTEM_CONFIGURATION_PATH: &str = "/etc/litebackup/client.json";
const DEFAULT_SESSION: &str = "default";

/// This process's user ID.
pub(crate) fn user_id() -> u32 {
    rustix::process::getuid().as_raw()
}

/// The newest format of a service install this SDK reads; Litebackup 2.0.0
/// wrote the first, 1. It is the service records' own number, not the
/// daemon's state format, and rises only when these records change.
const SERVICE_FORMAT: u64 = 1;

/// The runtime directory and user ID a service configuration file names, or
/// `None` when there is none. A file of a format before Litebackup 2.0.0's
/// or newer than this SDK reads is refused, so a caller never reaches
/// another socket.
fn runtime_directory(path: &Path) -> Result<Option<(PathBuf, Option<u32>)>> {
    let text = match std::fs::read_to_string(path) {
        Ok(text) => text,
        Err(error) if matches!(error.kind(), std::io::ErrorKind::NotFound | std::io::ErrorKind::NotADirectory) => {
            return Ok(None);
        }
        Err(error) => {
            return Err(Error::invalid_argument(format!("reading {} failed: {error}", path.display())));
        }
    };
    let configuration: serde_json::Value = serde_json::from_str(&text).unwrap_or_default();
    let not_service = || {
        Error::invalid_argument(format!(
            "{} is not a Litebackup 2.0.0 service configuration; start a fresh installation of Litebackup 2.0.0",
            path.display()
        ))
    };
    // The format is checked first: a newer one may change every other field.
    let Some(service_format @ 1..) = configuration.get("format").and_then(serde_json::Value::as_u64) else {
        return Err(not_service());
    };
    if service_format > SERVICE_FORMAT {
        return Err(Error::invalid_argument(format!(
            "{} has service format {service_format}, newer than this SDK reads ({SERVICE_FORMAT}); upgrade the SDK",
            path.display()
        )));
    }
    let Some(directory) = configuration
        .get("runtime_directory")
        .and_then(serde_json::Value::as_str)
        .filter(|directory| !directory.is_empty())
    else {
        return Err(not_service());
    };
    let uid = configuration.get("uid").and_then(serde_json::Value::as_u64).and_then(|uid| u32::try_from(uid).ok());
    Ok(Some((PathBuf::from(directory), uid)))
}

/// Whether a session name is one the command accepts: `[a-z0-9._-]`,
/// starting with a letter or digit.
fn valid_session(name: &str) -> bool {
    let mut bytes = name.bytes();
    bytes.next().is_some_and(|first| first.is_ascii_lowercase() || first.is_ascii_digit())
        && bytes.all(|byte| byte.is_ascii_lowercase() || byte.is_ascii_digit() || matches!(byte, b'.' | b'_' | b'-'))
}

/// The session name and its socket path.
///
/// Where `litebackup install service` ran as root, root and the service's
/// user use the service's socket; where a user installed a service of their
/// own, that user uses the directory it saved. Everyone else uses
/// `$XDG_RUNTIME_DIR/litebackup/<session>/client.sock`, or a per-user
/// directory under the temporary directory, which must be this user's alone.
pub(crate) fn session_socket(session: Option<&str>, environment: &Environment) -> Result<(String, PathBuf)> {
    session_socket_with(session, environment, Path::new(SYSTEM_CONFIGURATION_PATH))
}

pub(crate) fn session_socket_with(
    session: Option<&str>,
    environment: &Environment,
    system_configuration: &Path,
) -> Result<(String, PathBuf)> {
    let name = session
        .filter(|session| !session.is_empty())
        .or_else(|| environment.text("LITEBACKUP_SESSION"))
        .unwrap_or(DEFAULT_SESSION)
        .to_owned();
    if !valid_session(&name) {
        return Err(Error::invalid_argument(format!(
            "session names use [a-z0-9._-] and start with a letter or digit, got {name:?}"
        )));
    }
    let socket = |directory: &Path| directory.join(&name).join("client.sock");
    let uid = user_id();
    if let Some((directory, service_uid)) = runtime_directory(system_configuration)?
        && (uid == 0 || service_uid == Some(uid))
    {
        return Ok((name.clone(), socket(&directory)));
    }
    let home = environment.home();
    // A relative HOME is refused, as the litebackup command refuses it.
    if !home.is_absolute() {
        let relative = home.display().to_string();
        return Err(Error::invalid_argument(format!(
            "no home directory to keep Litebackup's files in (HOME is {relative:?}); set HOME to an absolute directory"
        )));
    }
    if let Some((directory, _)) = runtime_directory(&home.join(".config/litebackup/service.json"))? {
        return Ok((name.clone(), socket(&directory)));
    }
    // A relative XDG_RUNTIME_DIR is ignored, as the litebackup command does.
    let runtime_root = if let Some(runtime) =
        environment.non_empty("XDG_RUNTIME_DIR").filter(|runtime| Path::new(runtime).is_absolute())
    {
        PathBuf::from(runtime)
    } else {
        let temporary = environment.non_empty("TMPDIR").map_or_else(std::env::temp_dir, PathBuf::from);
        if !temporary.is_absolute() {
            let relative = temporary.display().to_string();
            return Err(Error::invalid_argument(format!(
                "no temporary directory for the client socket (TMPDIR is {relative:?}); set XDG_RUNTIME_DIR or TMPDIR to an absolute directory"
            )));
        }
        let root = temporary.join(format!("litebackup-{uid}"));
        private_runtime_directory(&root, uid)?;
        root
    };
    Ok((name.clone(), socket(&runtime_root.join("litebackup"))))
}

/// Makes sure the per-user runtime directory used without `XDG_RUNTIME_DIR`
/// is this user's own. The temporary directory is shared, so another local
/// user could create it first and answer as the daemon. It is created with
/// mode 0700 when missing; one that is a symlink, is not a directory, belongs
/// to another user, or is open to anyone else is refused, as the command
/// refuses it.
fn private_runtime_directory(directory: &Path, uid: u32) -> Result<()> {
    if let Err(error) = std::fs::DirBuilder::new().mode(0o700).create(directory)
        && error.kind() != std::io::ErrorKind::AlreadyExists
    {
        return Err(Error::invalid_argument(format!("creating {} failed: {error}", directory.display())));
    }
    // No permission bit for the group or anyone else.
    let shared_bits = 0o077;
    let own = std::fs::symlink_metadata(directory)
        .is_ok_and(|metadata| metadata.is_dir() && metadata.uid() == uid && metadata.mode() & shared_bits == 0);
    if own {
        return Ok(());
    }
    Err(Error::invalid_argument(format!(
        "{} is not a directory of this user's alone; remove it or set XDG_RUNTIME_DIR to this user's own directory",
        directory.display()
    )))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn session_names_follow_the_command() {
        assert!(valid_session("default"));
        assert!(valid_session("a.b-c_9"));
        assert!(!valid_session("Default"));
        assert!(!valid_session("-a"));
        assert!(!valid_session(""));
    }

    /// A temporary HOME holding a user service file, and a system service file beside it.
    fn service_files() -> (tempfile::TempDir, PathBuf, PathBuf) {
        let directory = tempfile::tempdir().expect("temporary directory");
        let service = directory.path().join(".config/litebackup/service.json");
        std::fs::create_dir_all(service.parent().expect("service directory")).expect("service directory");
        let system = directory.path().join("client.json");
        (directory, system, service)
    }

    #[test]
    fn service_files_hold_the_session_socket() {
        let (directory, system, service) = service_files();
        let environment = Environment::from_variables([("HOME", directory.path())]);
        std::fs::write(&service, r#"{"format":1,"runtime_directory":"/var/run/litebackup-user"}"#).expect("write");
        let resolved = session_socket_with(Some("web"), &environment, &system).expect("user service");
        assert_eq!(resolved.1, PathBuf::from("/var/run/litebackup-user/web/client.sock"));
        let content = format!(r#"{{"format":1,"uid":{},"runtime_directory":"/run/litebackup"}}"#, user_id());
        std::fs::write(&system, content).expect("write");
        let resolved = session_socket_with(Some("web"), &environment, &system).expect("system service");
        assert_eq!(resolved.1, PathBuf::from("/run/litebackup/web/client.sock"));
    }

    #[test]
    fn unsupported_service_format() {
        let (directory, system, service) = service_files();
        let environment =
            Environment::from_variables([("HOME", directory.path()), ("XDG_RUNTIME_DIR", directory.path())]);
        for path in [&system, &service] {
            for content in [
                r#"{"runtime_directory":"/run/litebackup"}"#,
                r#"{"format":"1.10.0","uid":0,"runtime_directory":"/run/litebackup"}"#,
                r#"{"format":"1.12.0","runtime_directory":"/run/litebackup"}"#,
                r#"{"format":1.5,"runtime_directory":"/run/litebackup"}"#,
                r#"{"format":1}"#,
                "not JSON",
            ] {
                std::fs::write(path, content).expect("write");
                let error = session_socket_with(None, &environment, &system).expect_err(content);
                assert_eq!(error.code().as_str(), "invalid_argument");
                assert!(error.message().contains("start a fresh installation of Litebackup 2.0.0"), "{error}");
            }
            for content in [
                r#"{"format":2,"uid":0,"runtime_directory":"/run/litebackup"}"#,
                r#"{"format":2,"runtime_directory":{"default":"/run/litebackup"}}"#,
                r#"{"format":2,"runtime_directories":["/run/litebackup"]}"#,
            ] {
                std::fs::write(path, content).expect("write");
                let error = session_socket_with(None, &environment, &system).expect_err(content);
                assert!(error.message().contains("upgrade the SDK"), "{error}");
            }
            std::fs::write(path, r#"{"format":1,"uid":0,"runtime_directory":"/run/litebackup","future":true}"#)
                .expect("write");
            session_socket_with(None, &environment, &system).expect("an optional field is ignored");
            std::fs::remove_file(path).expect("remove");
        }
    }

    #[test]
    fn the_runtime_directory_holds_the_session_socket() {
        let environment = Environment::from_variables([("XDG_RUNTIME_DIR", "/run/user/7"), ("HOME", "/nonexistent")]);
        let resolved = session_socket_with(Some("work"), &environment, Path::new("/nonexistent/client.json"));
        assert_eq!(resolved.ok(), Some(("work".to_owned(), PathBuf::from("/run/user/7/litebackup/work/client.sock"))));
    }

    #[test]
    fn a_relative_home_or_temporary_directory_is_denied() {
        let directory = tempfile::tempdir().expect("temporary directory");
        let system = directory.path().join("client.json");
        let relative_home =
            Environment::from_variables([("HOME", Path::new("user")), ("XDG_RUNTIME_DIR", directory.path())]);
        let error = session_socket_with(None, &relative_home, &system).expect_err("a relative HOME");
        assert!(error.message().contains("set HOME to an absolute directory"), "{error}");
        let relative_temporary =
            Environment::from_variables([("HOME", directory.path()), ("TMPDIR", Path::new("tmp"))]);
        let error = session_socket_with(None, &relative_temporary, &system).expect_err("a relative TMPDIR");
        assert!(error.message().contains("set XDG_RUNTIME_DIR or TMPDIR"), "{error}");
    }
}
