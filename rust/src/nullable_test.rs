#[test]
fn nullable_response_families_preserve_null_and_present() {
    let fixture: serde_json::Value =
        serde_json::from_str(include_str!("../../testdata/contract/responses/nullable-values.json")).unwrap();
    macro_rules! check_model {
        ($name:literal, $model:ty) => {
            for variant in ["null", "zero"] {
                let wire = &fixture[variant][$name];
                let response: $model = serde_json::from_value(wire.clone()).unwrap();
                let encoded = serde_json::to_value(response).unwrap();
                for (field, absent_value) in fixture["null"][$name].as_object().unwrap() {
                    if absent_value.is_null() {
                        assert_eq!(&encoded[field], &wire[field], "{}.{}.{}", variant, $name, field);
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
