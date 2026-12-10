//! Writes `src/generated/models.rs` from the socket API spec,
//! `../client-openapi.yaml`: a struct for each response schema in the shape
//! the crate returns, and an enum with a variant per value for each closed
//! set, which keeps a value a newer daemon sends. Request schemas are left
//! out: the crate's options build request bodies. The module is private, and
//! `lib.rs` re-exports the public types. `scripts/test generate` runs it; CI
//! checks that the committed file is current.
//!
//! Usage: `cargo xtask [output file]`, from any directory of the crate; an
//! output file given is relative to the working directory. The spec, the
//! default output, and `rustfmt.toml` are found from the `CARGO_MANIFEST_DIR`
//! `cargo run` sets, so they belong to the invoking source tree, even when
//! Cargo reuses a cached binary.

use std::collections::BTreeSet;
use std::fmt::Write as _;
use std::path::{Path, PathBuf};
use std::process::{Command, ExitCode};

use yaml_rust2::{Yaml, YamlLoader};

/// Heads the file the generator writes.
const GENERATED_NOTICE: &str = "// Code generated from client-openapi.yaml by `cargo xtask`. DO NOT EDIT.";

/// How wide a doc comment's text may run, its `///` included.
const COMMENT_WIDTH: usize = 100;

/// Schemas that are not models: the error body the client decodes by hand,
/// and the empty answer.
const SKIPPED_SCHEMAS: [&str; 2] = ["Error", "Empty"];

/// Schemas the crate decodes but does not export: answers it unwraps or
/// reads as a `Page`, and the readiness answer the crate completes.
const CRATE_SCHEMAS: [&str; 6] =
    ["BackupList", "ReplicaResult", "DatabaseStatusList", "VersionList", "EventList", "WriterReadiness"];

/// Schemas whose Rust name differs from the spec's: the crate's `Failover`
/// is the handle that follows one, and its `WriterReadiness` holds what the
/// SDK adds to the daemon's answer.
const RENAMED_SCHEMAS: [(&str, &str); 2] = [("Failover", "FailoverStatus"), ("WriterReadiness", "ReadinessAnswer")];

/// The name of each enum a schema writes inline, by schema and field. One
/// name may serve several fields with the same values.
const INLINE_ENUMS: [(&str, &str, &str); 6] = [
    ("DatabaseStatus", "role", "Role"),
    ("Failover", "role", "Role"),
    ("DatabaseStatus", "state", "DatabaseState"),
    ("AcquireResult", "decision", "AcquireDecision"),
    ("ReplicaRequest", "write_protection", "WriteProtection"),
    ("BackupRequest", "watch", "WatchMethod"),
];

/// Fields the spec types as plain strings that hold an enum's values.
const ENUM_FIELDS: [(&str, &str, &str); 4] = [
    ("PrefixReplica", "write_protection", "WriteProtection"),
    ("BackupRule", "watch", "WatchMethod"),
    ("Status", "watch", "WatchMethod"),
    ("Event", "role", "Role"),
];

/// Values a closed set holds beyond the spec's, which the SDK sets itself,
/// each with what it means.
const SDK_ONLY_VALUES: [(&str, &str, &str); 11] = [
    ("Role", "unknown", "a role the daemon has not confirmed; the SDK sets it, and the daemon never sends it"),
    ("Durability", "none", "no wait at all, where an operation accepts it, as a shutdown does"),
    ("ReadinessReason", "unknown_role", "the failover handle has not heard its role; the SDK answers it"),
    ("ReadinessReason", "unavailable", "the daemon did not answer in time or is paused; the SDK answers it"),
    ("ErrorCode", "binary_not_found", "no litebackup binary was found, or the explicit binary path names no file"),
    ("ErrorCode", "connection_failed", "the socket refused the connection or closed it mid-call"),
    ("ErrorCode", "daemon_unsupported", "the daemon is older than this SDK's minimum daemon version"),
    ("ErrorCode", "closed", "the client, or the pool, was closed"),
    ("ErrorCode", "invalid_response", "the daemon answered 200 with a body this SDK cannot decode"),
    ("ErrorCode", "lease_cleanup_failed", "a pool could not close a leased database or release it"),
    ("ErrorCode", "backup_failed", "a foreground backup failed without a code of its own"),
];

/// A shorter description than the spec's, for an enum whose spec
/// description is meant for the wire.
const ENUM_DESCRIPTIONS: [(&str, &str); 2] = [
    (
        "ErrorCode",
        "What went wrong, in one word: the daemon's codes, and those this SDK raises itself with status 0. \
         client-openapi.yaml says when the daemon answers each.",
    ),
    ("WatchMethod", "How the daemon notices a change to a backed-up file: inotify, or polling once a second."),
];

/// How a field's public shape differs from its wire shape.
#[derive(Clone, Copy)]
enum FieldShape {
    /// A nullable boolean the wire may leave out, read as false.
    AbsentAsFalse,
    /// Whole milliseconds as a `std::time::Duration`, under the name given.
    Millis(&'static str),
    /// Whole milliseconds, which may be negative, as a
    /// `jiff::SignedDuration`, under the name given.
    SignedMillis(&'static str),
    /// Text the wire sends empty for none, as an `Option`.
    EmptyAsNone,
    /// The field under another name.
    Renamed(&'static str),
}

/// The fields whose public shape differs from the wire's, by schema and field.
const FIELD_SHAPES: [(&str, &str, FieldShape); 8] = [
    ("DatabaseStatus", "draining", FieldShape::AbsentAsFalse),
    ("DatabaseStatus", "maintenance", FieldShape::AbsentAsFalse),
    ("DatabaseStatus", "offload_on_release", FieldShape::AbsentAsFalse),
    ("Writer", "lease_remaining_millis", FieldShape::SignedMillis("lease_remaining")),
    ("Writer", "writer_machine_label", FieldShape::EmptyAsNone),
    ("WriterReadiness", "lease_remaining_millis", FieldShape::SignedMillis("lease_remaining")),
    ("BackupRule", "latency_millis", FieldShape::Millis("latency")),
    ("Status", "client_version", FieldShape::Renamed("daemon_version")),
];

/// Descriptions of reshaped fields whose spec description speaks of the wire.
const FIELD_DESCRIPTIONS: [(&str, &str, &str); 2] = [
    ("Writer", "writer_machine_label", "The machine label of the writer, or none when nobody holds the lock."),
    ("Status", "client_version", "The version of the litebackup daemon, as the server calls its client."),
];

/// Rust keywords a wire name may be, written as raw identifiers.
const KEYWORDS: [&str; 6] = ["type", "match", "ref", "move", "use", "where"];

fn main() -> ExitCode {
    let crate_directory = crate_directory();
    let output =
        std::env::args_os().nth(1).map_or_else(|| crate_directory.join("src/generated/models.rs"), PathBuf::from);
    match write_models(&crate_directory, &output) {
        Ok(()) => ExitCode::SUCCESS,
        Err(message) => {
            eprintln!("xtask: {message}");
            ExitCode::FAILURE
        }
    }
}

/// The litebackup crate's directory: the parent of the `xtask` manifest
/// `cargo run` names in `CARGO_MANIFEST_DIR`, so the generator works from any
/// directory, or the working directory when run directly.
fn crate_directory() -> PathBuf {
    match std::env::var_os("CARGO_MANIFEST_DIR") {
        Some(manifest_directory) => {
            let manifest_directory = PathBuf::from(manifest_directory);
            manifest_directory.parent().map_or(manifest_directory.clone(), Path::to_path_buf)
        }
        None => PathBuf::from("."),
    }
}

/// Reads the spec beside the crate and writes the formatted models file,
/// with the crate's rustfmt settings.
fn write_models(crate_directory: &Path, output: &Path) -> Result<(), String> {
    let spec_path = crate_directory.join("../client-openapi.yaml");
    let text =
        std::fs::read_to_string(&spec_path).map_err(|error| format!("reading {}: {error}", spec_path.display()))?;
    let documents = YamlLoader::load_from_str(&text).map_err(|error| format!("parsing the spec: {error}"))?;
    let spec = documents.first().ok_or("the spec is empty")?;
    let schemas = entries(&spec["components"]["schemas"], "components.schemas")?;
    let source = Models::new(&schemas)?.source()?;
    std::fs::write(output, source).map_err(|error| format!("writing {}: {error}", output.display()))?;
    // The crate's settings, which rustfmt finds on its own only for an output
    // inside the crate.
    let status = Command::new("rustfmt")
        .args(["--edition", "2024", "--config-path"])
        .arg(crate_directory.join("rustfmt.toml"))
        .arg(output)
        .status()
        .map_err(|error| format!("running rustfmt: {error}"))?;
    if !status.success() {
        return Err(format!("rustfmt failed on {}: {status}", output.display()));
    }
    Ok(())
}

/// The key and value of each entry of a mapping, in the spec's order.
fn entries<'spec>(value: &'spec Yaml, place: &str) -> Result<Vec<(&'spec str, &'spec Yaml)>, String> {
    let mapping = value.as_hash().ok_or_else(|| format!("{place} is not a mapping"))?;
    mapping
        .iter()
        .map(|(key, entry)| {
            key.as_str().map(|name| (name, entry)).ok_or_else(|| format!("{place} has a key that is not text"))
        })
        .collect()
}

/// A mapping's text field, or None when it is missing.
fn text<'spec>(value: &'spec Yaml, key: &str) -> Option<&'spec str> {
    value[key].as_str()
}

/// The text values of an enum, or none when the value has no enum.
fn enum_values(value: &Yaml, place: &str) -> Result<Vec<String>, String> {
    match &value["enum"] {
        Yaml::BadValue => Ok(Vec::new()),
        Yaml::Array(values) => values
            .iter()
            .map(|entry| {
                entry.as_str().map(str::to_owned).ok_or_else(|| format!("{place} has an enum value that is not text"))
            })
            .collect(),
        _ => Err(format!("{place}'s enum is not a list")),
    }
}

/// The schema name a `$ref` points at. A nullable reference is written as a
/// single-element `allOf` holding the `$ref`, and names the same schema.
fn reference_name(value: &Yaml) -> Option<&str> {
    let reference = match &value["allOf"] {
        Yaml::Array(items) if items.len() == 1 => text(&items[0], "$ref"),
        _ => text(value, "$ref"),
    };
    reference.and_then(|reference| reference.strip_prefix("#/components/schemas/"))
}

/// Whether a property may be null.
fn nullable(value: &Yaml) -> bool {
    value["nullable"].as_bool() == Some(true)
}

/// A wire value such as `role_changed` or `download-started` as the variant
/// `RoleChanged`.
fn variant_name(wire_value: &str) -> String {
    let mut name = String::with_capacity(wire_value.len());
    let mut upper = true;
    for character in wire_value.chars() {
        if !character.is_ascii_alphanumeric() {
            upper = true;
        } else if upper {
            name.push(character.to_ascii_uppercase());
            upper = false;
        } else {
            name.push(character);
        }
    }
    name
}

/// A wire field name as a Rust field name: itself, or a raw identifier for a keyword.
fn field_name(wire_name: &str) -> String {
    if KEYWORDS.contains(&wire_name) { format!("r#{wire_name}") } else { wire_name.to_owned() }
}

/// Text as doc comment lines at the indent, wrapped to `COMMENT_WIDTH`, with
/// the characters rustdoc reads as links or HTML escaped. The spec's
/// lowercase fragments become sentences.
fn doc_comment(text: &str, indent: &str) -> String {
    let mut sentence = text.trim().to_owned();
    if let Some(first) = sentence.chars().next() {
        sentence.replace_range(..first.len_utf8(), &first.to_uppercase().to_string());
    }
    if !sentence.ends_with(['.', '!', '?', ':']) {
        sentence.push('.');
    }
    let escaped = sentence.replace('[', "\\[").replace(']', "\\]").replace('<', "\\<").replace('>', "\\>");
    let width = COMMENT_WIDTH - indent.len() - 4;
    let mut lines: Vec<String> = vec![String::new()];
    for word in escaped.split_whitespace() {
        let line_count = lines.len();
        let last = &mut lines[line_count - 1];
        if !last.is_empty() && last.len() + word.len() + 1 > width {
            lines.push(word.to_owned());
        } else {
            if !last.is_empty() {
                last.push(' ');
            }
            last.push_str(word);
        }
    }
    lines.iter().fold(String::new(), |mut comment, line| {
        let _ = writeln!(comment, "{indent}/// {line}");
        comment
    })
}

/// One value of a closed set: its wire spelling, and what it means when the
/// SDK adds it.
struct EnumValue {
    wire: String,
    meaning: Option<&'static str>,
}

/// A closed set to write: its name, description, and values.
struct ClosedSet {
    name: String,
    description: String,
    values: Vec<EnumValue>,
}

/// The models of the spec's schemas.
struct Models<'spec> {
    schemas: &'spec [(&'spec str, &'spec Yaml)],
    enums: Vec<ClosedSet>,
}

impl<'spec> Models<'spec> {
    /// Collects the enums: the spec's string schemas, the inline enums
    /// `INLINE_ENUMS` names, and the values `SDK_ONLY_VALUES` adds.
    fn new(schemas: &'spec [(&'spec str, &'spec Yaml)]) -> Result<Self, String> {
        let mut models = Models { schemas, enums: Vec::new() };
        for (name, schema) in schemas {
            if SKIPPED_SCHEMAS.contains(name) || text(schema, "type") != Some("string") {
                continue;
            }
            let values = enum_values(schema, name)?;
            if !values.is_empty() {
                let description = text(schema, "description").unwrap_or_default().to_owned();
                models.add_enum(name, &description, &values);
            }
        }
        for (schema_name, field, enum_name) in INLINE_ENUMS {
            let property = &models.schema(schema_name)?["properties"][field];
            let values = enum_values(property, &format!("{schema_name}.{field}"))?;
            if values.is_empty() {
                return Err(format!("{schema_name}.{field} has no enum; update INLINE_ENUMS"));
            }
            let description = text(property, "description").unwrap_or_default().to_owned();
            models.add_enum(enum_name, &description, &values);
        }
        for (enum_name, value, meaning) in SDK_ONLY_VALUES {
            let closed_set = models
                .enums
                .iter_mut()
                .find(|closed_set| closed_set.name == enum_name)
                .ok_or_else(|| format!("the spec has no enum {enum_name}; update SDK_ONLY_VALUES"))?;
            if closed_set.values.iter().any(|known| known.wire == value) {
                return Err(format!("the spec's {enum_name} has {value} now; drop it from SDK_ONLY_VALUES"));
            }
            closed_set.values.push(EnumValue { wire: value.to_owned(), meaning: Some(meaning) });
        }
        for (enum_name, description) in ENUM_DESCRIPTIONS {
            if let Some(closed_set) = models.enums.iter_mut().find(|closed_set| closed_set.name == enum_name) {
                description.clone_into(&mut closed_set.description);
            }
        }
        Ok(models)
    }

    /// Adds an enum's values, merging those of an enum of the same name.
    fn add_enum(&mut self, name: &str, description: &str, values: &[String]) {
        if let Some(existing) = self.enums.iter_mut().find(|closed_set| closed_set.name == name) {
            for value in values {
                if !existing.values.iter().any(|known| known.wire == *value) {
                    existing.values.push(EnumValue { wire: value.clone(), meaning: None });
                }
            }
            return;
        }
        self.enums.push(ClosedSet {
            name: name.to_owned(),
            description: description.to_owned(),
            values: values.iter().map(|value| EnumValue { wire: value.clone(), meaning: None }).collect(),
        });
    }

    fn schema(&self, name: &str) -> Result<&'spec Yaml, String> {
        self.schemas
            .iter()
            .find(|(schema_name, _)| *schema_name == name)
            .map(|(_, schema)| *schema)
            .ok_or_else(|| format!("the spec has no schema {name}"))
    }

    /// The Rust name of a schema.
    fn type_name(name: &str) -> String {
        RENAMED_SCHEMAS
            .iter()
            .find(|(spec_name, _)| *spec_name == name)
            .map_or_else(|| name.to_owned(), |(_, rust_name)| (*rust_name).to_owned())
    }

    /// Whether a schema becomes a struct: an object that is not a request or skipped.
    fn written_struct(name: &str, schema: &Yaml) -> bool {
        text(schema, "type") == Some("object") && !SKIPPED_SCHEMAS.contains(&name) && !name.ends_with("Request")
    }

    /// The whole file.
    fn source(&self) -> Result<String, String> {
        let mut source = format!(
            "{GENERATED_NOTICE}\n\n\
             //! The socket API's answers, written from `client-openapi.yaml` in the\n\
             //! shape the crate returns. Fields keep their wire names, except that a\n\
             //! duration drops its unit (`latency` for `latency_millis`). Unknown fields\n\
             //! are ignored, and a required field the daemon leaves out or sends as null\n\
             //! reads as empty, zero, or false, so a newer daemon's answers keep\n\
             //! decoding; a field of the wrong type is `invalid_response`. Optional and\n\
             //! nullable fields are `Option`s, `None` when left out or null, except the\n\
             //! booleans the wire may leave out, which read as false. A closed set is an\n\
             //! enum whose `Unrecognized` variant holds a value this SDK does not know, or an\n\
             //! empty one when the daemon left a required value out.\n\
             #![allow(clippy::doc_markdown, reason = \"the descriptions are the spec's prose\")]\n\
             #![allow(clippy::struct_excessive_bools, reason = \"the answers hold the spec's flags\")]\n\n\
             use std::fmt;\n\n\
             use serde::{{Deserialize, Deserializer, Serialize, Serializer}};\n\n\
             use crate::model_fields::{{Absent, absent, null_as_absent}};\n"
        );
        for closed_set in &self.enums {
            source.push('\n');
            source.push_str(&enum_source(closed_set));
        }
        for (name, schema) in self.schemas {
            if Self::written_struct(name, schema) {
                source.push('\n');
                source.push_str(&self.struct_source(name, schema)?);
            }
        }
        Ok(source)
    }

    /// The Rust type of one field, without `Option`, and whether it is a list.
    fn field_type(&self, schema_name: &str, field: &str, property: &Yaml) -> Result<(String, bool), String> {
        if let Some((_, _, enum_name)) = INLINE_ENUMS
            .iter()
            .chain(ENUM_FIELDS.iter())
            .find(|(schema, name, _)| *schema == schema_name && *name == field)
        {
            return Ok(((*enum_name).to_owned(), false));
        }
        if !enum_values(property, field)?.is_empty() {
            return Err(format!("{schema_name}.{field} is an inline enum; name it in INLINE_ENUMS"));
        }
        if let Some(target) = reference_name(property) {
            let target_schema = self.schema(target)?;
            return match text(target_schema, "type") {
                Some("object") => Ok((Self::type_name(target), false)),
                Some("string") if !enum_values(target_schema, target)?.is_empty() => Ok((target.to_owned(), false)),
                _ => self.field_type(schema_name, field, target_schema),
            };
        }
        match text(property, "type") {
            Some("string") if text(property, "format") == Some("date-time") => {
                Ok(("jiff::Timestamp".to_owned(), false))
            }
            Some("string") => Ok(("String".to_owned(), false)),
            Some("integer") => Ok(("i64".to_owned(), false)),
            Some("boolean") => Ok(("bool".to_owned(), false)),
            Some("array") => {
                let (item, _) = self.field_type(schema_name, field, &property["items"])?;
                Ok((item, true))
            }
            _ => Err(format!("{schema_name}.{field} has a schema this generator does not write")),
        }
    }

    /// The doc text of a field: its description, else that of the schema it refers to.
    fn field_description(&self, field: &str, property: &Yaml) -> String {
        if let Some(description) = text(property, "description") {
            return description.to_owned();
        }
        if let Some(target) = reference_name(property)
            && let Some(description) = self.schema(target).ok().and_then(|schema| text(schema, "description"))
        {
            return description.to_owned();
        }
        format!("The daemon's `{field}`.")
    }

    fn struct_source(&self, name: &str, schema: &Yaml) -> Result<String, String> {
        let type_name = Self::type_name(name);
        let required: BTreeSet<&str> = match &schema["required"] {
            Yaml::Array(names) => names.iter().filter_map(Yaml::as_str).collect(),
            _ => BTreeSet::new(),
        };
        let visibility = if CRATE_SCHEMAS.contains(&name) { "pub(crate)" } else { "pub" };
        let description =
            text(schema, "description").map_or_else(|| format!("A `{name}` the daemon answers with."), str::to_owned);
        let mut source = doc_comment(&description, "");
        source.push_str("#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]\n");
        source.push_str("#[non_exhaustive]\n");
        let properties = match &schema["properties"] {
            Yaml::BadValue => Vec::new(),
            value => entries(value, name)?,
        };
        let _ = writeln!(source, "{visibility} struct {type_name} {{");
        // Each field and how the struct's absent value fills it.
        let mut absent_fields: Vec<(String, &str)> = Vec::new();
        for (field, property) in properties {
            let (field_type, list) = self.field_type(name, field, property)?;
            let description = FIELD_DESCRIPTIONS
                .iter()
                .find(|(schema_name, described, _)| *schema_name == name && *described == field)
                .map_or_else(|| self.field_description(field, property), |(_, _, text)| (*text).to_owned());
            source.push_str(&doc_comment(&description, "    "));
            let shape = FIELD_SHAPES
                .iter()
                .find(|(schema_name, shape_field, _)| *schema_name == name && *shape_field == field)
                .map(|(_, _, shape)| *shape);
            let (rust_name, rust_type, absent_value) = match shape {
                Some(FieldShape::AbsentAsFalse) => {
                    source.push_str("    #[serde(default, deserialize_with = \"null_as_absent\")]\n");
                    (field_name(field), "bool".to_owned(), "false")
                }
                Some(FieldShape::Millis(rust_name)) => {
                    let _ = writeln!(
                        source,
                        "    #[serde(\n        rename = \"{field}\",\n        default,\n        \
                         with = \"crate::model_fields::millis\",\n        \
                         skip_serializing_if = \"Option::is_none\"\n    )]"
                    );
                    (rust_name.to_owned(), "Option<std::time::Duration>".to_owned(), "None")
                }
                Some(FieldShape::SignedMillis(rust_name)) => {
                    let _ = writeln!(
                        source,
                        "    #[serde(\n        rename = \"{field}\",\n        default,\n        \
                         with = \"crate::model_fields::signed_millis\"\n    )]"
                    );
                    (rust_name.to_owned(), "Option<jiff::SignedDuration>".to_owned(), "None")
                }
                Some(FieldShape::EmptyAsNone) => {
                    source.push_str("    #[serde(default, with = \"crate::model_fields::empty_as_none\")]\n");
                    (field_name(field), "Option<String>".to_owned(), "None")
                }
                Some(FieldShape::Renamed(rust_name)) => {
                    let _ = writeln!(source, "    #[serde(rename = \"{field}\")]");
                    let (rust_type, absent_value) = plain_field(&mut source, &required, field, property, field_type);
                    (rust_name.to_owned(), rust_type, absent_value)
                }
                None if list && nullable(property) => {
                    source.push_str("    #[serde(default, skip_serializing_if = \"Option::is_none\")]\n");
                    (field_name(field), format!("Option<Vec<{field_type}>>"), "None")
                }
                None if list => {
                    source.push_str("    #[serde(default, deserialize_with = \"null_as_absent\")]\n");
                    (field_name(field), format!("Vec<{field_type}>"), "Vec::new()")
                }
                None => {
                    let (rust_type, absent_value) = plain_field(&mut source, &required, field, property, field_type);
                    (field_name(field), rust_type, absent_value)
                }
            };
            absent_fields.push((rust_name.clone(), absent_value));
            let _ = writeln!(source, "    {visibility} {rust_name}: {rust_type},");
        }
        source.push_str("}\n\n");
        let _ = writeln!(source, "impl Absent for {type_name} {{");
        source.push_str("    fn absent() -> Self {\n        Self {\n");
        for (field, absent_value) in absent_fields {
            let _ = writeln!(source, "            {field}: {absent_value},");
        }
        source.push_str("        }\n    }\n}\n");
        Ok(source)
    }
}

/// Writes the serde attribute of a field that is neither a list nor
/// reshaped, and returns its type and its absent value: the type itself for
/// a required field that may not be null, else an `Option`.
fn plain_field(
    source: &mut String,
    required: &BTreeSet<&str>,
    field: &str,
    property: &Yaml,
    field_type: String,
) -> (String, &'static str) {
    if required.contains(field) && !nullable(property) && field_type != "jiff::Timestamp" {
        source.push_str("    #[serde(default = \"absent\", deserialize_with = \"null_as_absent\")]\n");
        (field_type, "absent()")
    } else {
        source.push_str("    #[serde(default, skip_serializing_if = \"Option::is_none\")]\n");
        (format!("Option<{field_type}>"), "None")
    }
}

/// One closed set: its variants, `as_str`, conversions from text, `Display`,
/// and serde as the wire string.
fn enum_source(closed_set: &ClosedSet) -> String {
    let ClosedSet { name, description, values } = closed_set;
    let description = if description.is_empty() { format!("A `{name}` value.") } else { description.clone() };
    let mut source = doc_comment(&description, "");
    source.push_str("///\n/// A value this SDK does not know, from a newer daemon, decodes as\n");
    source.push_str("/// [`Unrecognized`](Self::Unrecognized) with the value as sent.\n");
    source.push_str("#[derive(Debug, Clone, PartialEq, Eq, Hash)]\n#[non_exhaustive]\n");
    let _ = writeln!(source, "pub enum {name} {{");
    for value in values {
        match value.meaning {
            Some(meaning) => source.push_str(&doc_comment(&format!("`{}`: {meaning}", value.wire), "    ")),
            None => {
                let _ = writeln!(source, "    /// `{}`.", value.wire);
            }
        }
        let _ = writeln!(source, "    {},", variant_name(&value.wire));
    }
    source.push_str("    /// A value this SDK does not know, as the daemon sent it.\n    Unrecognized(String),\n}\n\n");
    let _ = writeln!(source, "impl {name} {{");
    source.push_str("    /// The value as the wire spells it.\n    #[must_use]\n");
    source.push_str("    pub fn as_str(&self) -> &str {\n        match self {\n");
    for value in values {
        let _ = writeln!(source, "            Self::{} => {:?},", variant_name(&value.wire), value.wire);
    }
    source.push_str("            Self::Unrecognized(value) => value,\n        }\n    }\n\n");
    source.push_str("    /// The variant this SDK knows the value as, if any.\n");
    source.push_str("    fn known(value: &str) -> Option<Self> {\n        match value {\n");
    for value in values {
        let _ = writeln!(source, "            {:?} => Some(Self::{}),", value.wire, variant_name(&value.wire));
    }
    source.push_str("            _ => None,\n        }\n    }\n}\n\n");
    let _ = writeln!(source, "impl From<&str> for {name} {{");
    source.push_str("    fn from(value: &str) -> Self {\n");
    source.push_str("        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))\n    }\n}\n\n");
    let _ = writeln!(source, "impl From<String> for {name} {{");
    source.push_str("    fn from(value: String) -> Self {\n");
    source.push_str("        Self::known(&value).unwrap_or(Self::Unrecognized(value))\n    }\n}\n\n");
    let _ = writeln!(source, "impl std::str::FromStr for {name} {{");
    source.push_str("    type Err = std::convert::Infallible;\n\n");
    source.push_str(
        "    fn from_str(value: &str) -> Result<Self, Self::Err> {\n        Ok(Self::from(value))\n    }\n}\n\n",
    );
    let _ = writeln!(source, "impl fmt::Display for {name} {{");
    source.push_str("    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {\n");
    source.push_str("        formatter.write_str(self.as_str())\n    }\n}\n\n");
    let _ = writeln!(source, "impl Serialize for {name} {{");
    source.push_str("    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {\n");
    source.push_str("        serializer.serialize_str(self.as_str())\n    }\n}\n\n");
    let _ = writeln!(source, "impl<'de> Deserialize<'de> for {name} {{");
    source.push_str("    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {\n");
    source.push_str("        String::deserialize(deserializer).map(Self::from)\n    }\n}\n\n");
    let _ = writeln!(source, "impl Absent for {name} {{");
    source.push_str("    fn absent() -> Self {\n        Self::Unrecognized(String::new())\n    }\n}\n");
    source
}
