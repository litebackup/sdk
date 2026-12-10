//! Decoding helpers for the generated models.

use serde::{Deserialize, Deserializer, Serializer};

/// The value a required field holds when the daemon leaves it out or sends
/// null: empty, zero, or false, and for a closed set its `Unrecognized` variant
/// with an empty value. It is not `Default`, so no public type gets a
/// default that reads like a real value.
pub(crate) trait Absent {
    fn absent() -> Self;
}

impl Absent for String {
    fn absent() -> Self {
        Self::new()
    }
}

impl Absent for i64 {
    fn absent() -> Self {
        0
    }
}

impl Absent for bool {
    fn absent() -> Self {
        false
    }
}

impl<T> Absent for Vec<T> {
    fn absent() -> Self {
        Self::new()
    }
}

/// The absent value of a field's type, for `#[serde(default = "absent")]`.
pub(crate) fn absent<T: Absent>() -> T {
    T::absent()
}

/// Decodes a required field, reading null as its absent value, as a field
/// the daemon leaves out reads.
pub(crate) fn null_as_absent<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de> + Absent,
{
    Ok(Option::<T>::deserialize(deserializer)?.unwrap_or_else(T::absent))
}

/// Whole milliseconds on the wire as a [`std::time::Duration`]; a negative
/// count reads as zero.
pub(crate) mod millis {
    use std::time::Duration;

    use super::{Deserialize, Deserializer, Serializer};

    #[allow(clippy::ref_option, reason = "serde's serialize_with passes the field by reference")]
    pub(crate) fn serialize<S: Serializer>(value: &Option<Duration>, serializer: S) -> Result<S::Ok, S::Error> {
        match value {
            Some(duration) => serializer.serialize_u64(crate::wire::millis(*duration)),
            None => serializer.serialize_none(),
        }
    }

    pub(crate) fn deserialize<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Option<Duration>, D::Error> {
        let millis = Option::<i64>::deserialize(deserializer)?;
        Ok(millis.map(|millis| Duration::from_millis(u64::try_from(millis).unwrap_or(0))))
    }
}

/// Whole milliseconds on the wire, which may be negative, as a
/// [`jiff::SignedDuration`].
pub(crate) mod signed_millis {
    use jiff::SignedDuration;

    use super::{Deserialize, Deserializer, Serializer};

    #[allow(clippy::ref_option, reason = "serde's serialize_with passes the field by reference")]
    pub(crate) fn serialize<S: Serializer>(value: &Option<SignedDuration>, serializer: S) -> Result<S::Ok, S::Error> {
        match value {
            Some(duration) => {
                let millis = i64::try_from(duration.as_millis()).unwrap_or(i64::MAX);
                serializer.serialize_i64(millis)
            }
            None => serializer.serialize_none(),
        }
    }

    pub(crate) fn deserialize<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Option<SignedDuration>, D::Error> {
        Ok(Option::<i64>::deserialize(deserializer)?.map(SignedDuration::from_millis))
    }
}

/// Text the wire sends empty, or null, for none, as an `Option`; none goes
/// back on the wire as empty text.
pub(crate) mod empty_as_none {
    use super::{Deserialize, Deserializer, Serializer};

    #[allow(clippy::ref_option, reason = "serde's serialize_with passes the field by reference")]
    pub(crate) fn serialize<S: Serializer>(value: &Option<String>, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(value.as_deref().unwrap_or_default())
    }

    pub(crate) fn deserialize<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Option<String>, D::Error> {
        Ok(Option::<String>::deserialize(deserializer)?.filter(|text| !text.is_empty()))
    }
}
