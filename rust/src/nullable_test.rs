/// The fields whose 2.0 result shape reads null as a value instead of
/// keeping it: a boolean the daemon may leave out reads as `false`, and the
/// machine label as none, which encodes as the empty string.
fn shaped_fields() -> [(&'static str, &'static str, serde_json::Value); 4] {
    [
        ("database_status", "draining", serde_json::Value::Bool(false)),
        ("database_status", "maintenance", serde_json::Value::Bool(false)),
        ("database_status", "offload_on_release", serde_json::Value::Bool(false)),
        ("writer", "writer_machine_label", serde_json::Value::String(String::new())),
    ]
}

#[test]
fn nullable_response_families_preserve_null_and_present() {
    let shaped_fields = shaped_fields();
    let fixture: serde_json::Value =
        serde_json::from_str(include_str!("../../testdata/contract/responses/nullable-values.json")).unwrap();
    macro_rules! check_model {
        ($name:literal, $model:ty) => {
            for variant in ["null", "zero"] {
                let wire = &fixture[variant][$name];
                let response: $model = serde_json::from_value(wire.clone()).unwrap();
                let encoded = serde_json::to_value(response).unwrap();
                for (field, absent_value) in fixture["null"][$name].as_object().unwrap() {
                    if !absent_value.is_null() {
                        continue;
                    }
                    let shaped = shaped_fields.iter().find(|(model, name, _)| *model == $name && name == field);
                    match shaped {
                        Some((_, _, value)) if wire[field].is_null() => {
                            assert_eq!(&encoded[field], value, "{}.{}.{}", variant, $name, field);
                        }
                        _ => assert_eq!(&encoded[field], &wire[field], "{}.{}.{}", variant, $name, field),
                    }
                }
            }
        };
    }
    check_model!("event", crate::generated::models::Event);
    check_model!("synced_state", crate::generated::models::SyncedState);
    check_model!("archived_version", crate::generated::models::ArchivedVersion);
    check_model!("database_status", crate::generated::models::DatabaseStatus);
    check_model!("status", crate::generated::models::Status);
    check_model!("database_status_list", crate::generated::models::DatabaseStatusList);
    check_model!("restorable_version", crate::generated::models::RestorableVersion);
    check_model!("version_list", crate::generated::models::VersionList);
    check_model!("release_result", crate::generated::models::ReleaseResult);
    check_model!("writer", crate::generated::models::Writer);
    check_model!("backup_list", crate::generated::models::BackupList);
    check_model!("replica_result", crate::generated::models::ReplicaResult);
    check_model!("replica_list", crate::generated::models::ReplicaList);
    check_model!("event_list", crate::generated::models::EventList);
}
