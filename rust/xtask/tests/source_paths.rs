//! A cached generator must read and write the source tree that invokes it.
#![allow(clippy::expect_used, reason = "tests assert with expect")]

use std::path::Path;
use std::process::Command;

#[test]
fn cached_generator_uses_invoking_tree() {
    let spec = std::fs::read_to_string("../../client-openapi.yaml").expect("read crate spec");
    assert!(spec.contains("  schemas:\n"), "the spec has no schemas mapping");
    let directory = std::env::temp_dir().join(format!("litebackup-xtask-{}", std::process::id()));
    std::fs::create_dir(&directory).expect("create generator test directory");
    for schema in ["Alpha", "Beta"] {
        let sdk = directory.join(schema);
        let crate_directory = sdk.join("rust");
        std::fs::create_dir_all(crate_directory.join("src/generated")).expect("create source tree");
        std::fs::write(
            sdk.join("client-openapi.yaml"),
            spec.replacen(
                "  schemas:\n",
                &format!("  schemas:\n    {schema}:\n      type: string\n      enum: [ready]\n"),
                1,
            ),
        )
        .expect("write source tree spec");
        for explicit_output in [false, true] {
            let output = if explicit_output { "explicit.rs" } else { "src/generated/models.rs" };
            let mut generator = Command::new(env!("CARGO_BIN_EXE_xtask"));
            generator.current_dir(&crate_directory);
            if explicit_output {
                generator.arg(output);
            }
            let generated = generator.output().expect("start cached generator");
            assert!(generated.status.success(), "{}", String::from_utf8_lossy(&generated.stderr));
            assert_generated_schema(&crate_directory.join(output), schema);
        }
    }
    std::fs::remove_dir_all(directory).expect("remove source trees");
}

fn assert_generated_schema(output: &Path, schema: &str) {
    let source = std::fs::read_to_string(output).expect("read generated models in invoking source tree");
    assert!(source.contains(&format!("pub struct {schema}(")), "wrong source tree spec: {source}");
}
