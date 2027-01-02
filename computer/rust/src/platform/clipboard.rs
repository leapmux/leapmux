//! The rule for a clipboard whose content an agent or a viewer must not read.
//!
//! Never logs clipboard contents.

use crate::backend::BackendError;

/// The text of the clipboard, with what the system reports about it.
#[derive(Default)]
pub struct ClipboardText {
    /// Empty when `is_confidential` is set.
    pub text: String,
    /// The application that wrote the content marked it as a secret, as a password manager does.
    pub is_confidential: bool,
}

impl ClipboardText {
    /// Content without its text, for a backend that found the mark of a secret.
    #[cfg(any(target_os = "linux", target_os = "windows", test))]
    #[must_use]
    pub fn confidential() -> Self {
        Self {
            is_confidential: true,
            ..Default::default()
        }
    }

    /// Returns the text for the `clipboard` query.
    ///
    /// # Errors
    /// Refuses content that its application marked as a secret.
    pub fn into_readable(self) -> Result<String, BackendError> {
        if self.is_confidential {
            return Err(BackendError::host_paused(
                "The clipboard holds confidential content, such as a password, so LeapMux does \
                 not read it",
            ));
        }
        Ok(self.text)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::proto::leapmux::v1::RpcErrorReason;

    #[test]
    fn only_content_with_the_mark_of_a_secret_is_refused() {
        let content = |is_confidential| ClipboardText {
            text: "hunter2".into(),
            is_confidential,
        };
        for secret in [ClipboardText::confidential(), content(true)] {
            let error = secret.into_readable().unwrap_err();
            assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
            assert!(!error.message.contains("hunter2"));
        }
        assert_eq!(content(false).into_readable().as_deref(), Ok("hunter2"));
        assert_eq!(ClipboardText::default().into_readable().as_deref(), Ok(""));
    }
}
