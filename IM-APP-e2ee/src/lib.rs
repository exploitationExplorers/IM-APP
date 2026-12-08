mod ffi;

use anyhow::{Context, Result, bail, ensure};
use base64::{Engine, engine::general_purpose::STANDARD};
use openmls::prelude::tls_codec::{Deserialize as _, Serialize as _};
use openmls::prelude::*;
use openmls_basic_credential::SignatureKeyPair;
use openmls_rust_crypto::OpenMlsRustCrypto;
use serde::Deserialize;
use serde_json::{Value, json};
use std::collections::BTreeMap;
use std::time::{SystemTime, UNIX_EPOCH};

const SUITE: Ciphersuite = Ciphersuite::MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519;
const MAX_WIRE_BYTES: usize = 24 * 1024;
const MAX_STATE_BYTES: usize = 2 * 1024 * 1024;
const STATE_VERSION: u8 = 4;

#[derive(Clone, Debug, Deserialize, serde::Serialize)]
struct GroupBinding {
    conversation: String,
    transcript_hash: String,
    policy_revision: u64,
}

#[derive(Deserialize)]
#[serde(untagged)]
enum StoredGroupBinding {
    Current(GroupBinding),
    Legacy(String),
}

#[derive(Deserialize)]
struct DeviceState {
    version: u8,
    identity: String,
    signer: SignatureKeyPair,
    key_package: String,
    #[serde(default)]
    conversations: BTreeMap<String, Vec<u8>>,
    #[serde(default)]
    groups: BTreeMap<String, StoredGroupBinding>,
    storage: Vec<(Vec<u8>, Vec<u8>)>,
}

pub struct Device {
    identity: String,
    key_package: String,
    signer: SignatureKeyPair,
    provider: OpenMlsRustCrypto,
    groups: BTreeMap<String, GroupBinding>,
}

impl Device {
    pub fn new(identity: &str) -> Result<Self> {
        ensure!(
            !identity.is_empty() && identity.len() <= 128,
            "invalid device identity"
        );
        let provider = OpenMlsRustCrypto::default();
        let signer = SignatureKeyPair::new(SUITE.signature_algorithm())?;
        let key_package = generate_key_package(&provider, &signer, credential(identity, &signer))?;
        Ok(Self {
            identity: identity.to_owned(),
            key_package,
            signer,
            provider,
            groups: BTreeMap::new(),
        })
    }

    /// Only call with state authenticated and decrypted by the platform vault.
    pub fn restore(identity: &str, bytes: &[u8]) -> Result<Self> {
        ensure!(bytes.len() <= MAX_STATE_BYTES, "MLS state too large");
        let state: DeviceState =
            serde_json::from_slice(bytes).map_err(|_| anyhow::anyhow!("invalid MLS state"))?;
        ensure!(
            matches!(state.version, 2 | 3 | STATE_VERSION) && state.identity == identity,
            "incompatible MLS state or device identity"
        );
        let groups = if state.version == 2 {
            state
                .conversations
                .into_iter()
                .map(|(conversation, id)| (STANDARD.encode(id), GroupBinding {
                    conversation,
                    transcript_hash: String::new(),
                    policy_revision: 0,
                }))
                .collect()
        } else {
            state.groups.into_iter().filter_map(|(id, stored)| match stored {
                StoredGroupBinding::Current(binding) => Some((id, binding)),
                // Version 3 did not bind a group to a transcript. Keep the
                // group readable for history, but never allow it to send until
                // a fresh, policy-bound session is established.
                StoredGroupBinding::Legacy(conversation) => Some((id, GroupBinding {
                    conversation,
                    transcript_hash: String::new(),
                    policy_revision: 0,
                })),
            }).collect()
        };
        let provider = OpenMlsRustCrypto::default();
        *provider
            .storage()
            .values
            .write()
            .map_err(|_| anyhow::anyhow!("storage lock failed"))? =
            state.storage.into_iter().collect();
        Ok(Self {
            identity: state.identity,
            key_package: state.key_package,
            signer: state.signer,
            provider,
            groups,
        })
    }

    pub fn public_key_package(&self) -> &str {
        &self.key_package
    }

    /// Contains private keys. The caller must encrypt this before writing to disk.
    pub fn snapshot(&self) -> Result<Vec<u8>> {
        let storage = self
            .provider
            .storage()
            .values
            .read()
            .map_err(|_| anyhow::anyhow!("storage lock failed"))?;
        let bytes = serde_json::to_vec(&json!({
            "version": STATE_VERSION,
            "identity": self.identity,
            "key_package": self.key_package,
            "signer": self.signer,
            "groups": self.groups,
            "storage": storage.iter().collect::<Vec<_>>(),
        }))?;
        ensure!(bytes.len() <= MAX_STATE_BYTES, "MLS state too large");
        Ok(bytes)
    }

    pub fn apply(&mut self, command: Command) -> Result<Value> {
        if matches!(&command, Command::GenerateKeyPackage) {
            let package = generate_key_package(
                &self.provider,
                &self.signer,
                credential(&self.identity, &self.signer),
            )?;
            self.key_package = package;
            return Ok(json!({ "key_package": self.key_package }));
        }
        let previous_storage = self
            .provider
            .storage()
            .values
            .read()
            .map_err(|_| anyhow::anyhow!("storage lock failed"))?
            .clone();
        let result = handle(
            &self.provider,
            &self.signer,
            &credential(&self.identity, &self.signer),
            &mut self.groups,
            command,
        );
        if result.is_err() {
            // An OpenMLS operation may consume a key before additional checks finish.
            *self
                .provider
                .storage()
                .values
                .write()
                .map_err(|_| anyhow::anyhow!("storage lock failed"))? = previous_storage;
        }
        result
    }
}

fn credential(identity: &str, signer: &SignatureKeyPair) -> CredentialWithKey {
    CredentialWithKey {
        credential: BasicCredential::new(identity.as_bytes().to_vec()).into(),
        signature_key: signer.to_public_vec().into(),
    }
}

fn generate_key_package(
    provider: &OpenMlsRustCrypto,
    signer: &SignatureKeyPair,
    credential: CredentialWithKey,
) -> Result<String> {
    let bundle = KeyPackage::builder().build(SUITE, provider, signer, credential)?;
    Ok(STANDARD.encode(bundle.key_package().tls_serialize_detached()?))
}

fn load_group(
    provider: &OpenMlsRustCrypto,
    groups: &BTreeMap<String, GroupBinding>,
    conversation: &str,
    group_id: Option<&str>,
) -> Result<MlsGroup> {
    let encoded = match group_id {
        Some(id) if groups.get(id).is_some_and(|bound| bound.conversation == conversation) => id,
        Some(_) => bail!("MLS group is not bound to this conversation"),
        None => {
            let mut candidates = groups
                .iter()
                .filter(|(_, bound)| bound.conversation == conversation && !bound.transcript_hash.is_empty());
            let (id, _) = candidates.next().context("session is not initialized")?;
            ensure!(
                candidates.next().is_none(),
                "MLS group ID required for this conversation"
            );
            id
        }
    };
    let id = STANDARD
        .decode(encoded)
        .context("invalid saved MLS group ID")?;
    MlsGroup::load(provider.storage(), &GroupId::from_slice(&id))?
        .context("group missing from MLS state")
}

fn load_policy_group(
    provider: &OpenMlsRustCrypto,
    groups: &BTreeMap<String, GroupBinding>,
    conversation: &str,
    group_id: Option<&str>,
    transcript_hash: &str,
    policy_revision: u64,
) -> Result<MlsGroup> {
    let matches_policy = |binding: &GroupBinding| {
        binding.conversation == conversation
            && binding.transcript_hash == transcript_hash
            && binding.policy_revision == policy_revision
    };
    let selected = match group_id {
        Some(id) => {
            let binding = groups.get(id).context("MLS group is not initialized")?;
            ensure!(binding.conversation == conversation, "MLS group is not bound to this conversation");
            ensure!(matches_policy(binding), "MLS group is bound to a different policy");
            id
        }
        None => {
            let mut candidates = groups.iter().filter(|(_, binding)| matches_policy(binding));
            let (id, _) = candidates.next().context("MLS group is bound to a different policy")?;
            ensure!(candidates.next().is_none(), "MLS group ID required for this conversation");
            id
        }
    };
    load_group(provider, groups, conversation, Some(selected))
}

fn validate_conversation(conversation: &str) -> Result<()> {
    ensure!(
        !conversation.is_empty() && conversation.len() <= 256,
        "invalid conversation ID"
    );
    Ok(())
}

fn validate_policy_binding(transcript_hash: &str, policy_revision: u64) -> Result<()> {
    ensure!(
        transcript_hash.len() == 64
            && transcript_hash.bytes().all(|byte| byte.is_ascii_hexdigit() && !byte.is_ascii_uppercase())
            && policy_revision > 0,
        "invalid E2EE policy binding"
    );
    Ok(())
}

#[derive(Deserialize)]
#[serde(tag = "action", rename_all = "snake_case")]
pub enum Command {
    GenerateKeyPackage,
    Create {
        conversation: String,
        key_package: String,
        peer_identity: String,
        expires_at: Option<u64>,
        transcript_hash: Option<String>,
        policy_revision: Option<u64>,
    },
    Join {
        conversation: String,
        welcome: String,
        group_id: String,
        peer_identity: String,
        transcript_hash: String,
        policy_revision: u64,
    },
    BindGroup {
        conversation: String,
        group_id: String,
        transcript_hash: String,
        policy_revision: u64,
    },
    Send {
        conversation: String,
        group_id: Option<String>,
        message: String,
        transcript_hash: String,
        policy_revision: u64,
        text: String,
    },
    Receive {
        conversation: String,
        group_id: Option<String>,
        message: String,
        transcript_hash: String,
        policy_revision: u64,
        sender: String,
        ciphertext: String,
    },
}

fn read_wire(encoded: &str) -> Result<MlsMessageIn> {
    let bytes = STANDARD.decode(encoded).context("invalid MLS base64")?;
    ensure!(bytes.len() <= MAX_WIRE_BYTES, "MLS message too large");
    MlsMessageIn::tls_deserialize_exact(bytes).context("invalid MLS message")
}

fn write_wire(message: MlsMessageOut) -> Result<String> {
    let bytes = message.to_bytes()?;
    ensure!(bytes.len() <= MAX_WIRE_BYTES, "MLS message too large");
    Ok(STANDARD.encode(bytes))
}

fn binding(
    conversation: &str,
    message: &str,
    transcript_hash: &str,
    policy_revision: u64,
) -> Result<Vec<u8>> {
    Ok(serde_json::to_vec(&(
        conversation,
        message,
        transcript_hash,
        policy_revision,
    ))?)
}

fn handle(
    provider: &OpenMlsRustCrypto,
    signer: &SignatureKeyPair,
    credential: &CredentialWithKey,
    groups: &mut BTreeMap<String, GroupBinding>,
    command: Command,
) -> Result<Value> {
    match command {
        Command::GenerateKeyPackage => bail!("KeyPackage command must be handled by the device"),
        Command::Create {
            conversation,
            key_package,
            peer_identity,
            expires_at,
            transcript_hash,
            policy_revision,
        } => {
            validate_conversation(&conversation)?;
            if let Some(hash) = &transcript_hash {
                validate_policy_binding(hash, policy_revision.unwrap_or_default())?;
            } else {
                ensure!(policy_revision.is_none(), "incomplete E2EE policy binding");
            }
            let bytes = STANDARD
                .decode(key_package)
                .context("invalid KeyPackage base64")?;
            ensure!(bytes.len() <= 8192, "KeyPackage too large");
            let peer =
                KeyPackageIn::tls_deserialize_exact(bytes).context("invalid MLS KeyPackage")?;
            let peer = peer.validate(provider.crypto(), ProtocolVersion::Mls10)?;
            ensure!(peer.ciphersuite() == SUITE, "ciphersuite mismatch");
            let peer_credential = peer.leaf_node().credential();
            ensure!(
                !peer_identity.is_empty()
                    && peer_credential.credential_type() == CredentialType::Basic
                    && peer_credential.serialized_content() == peer_identity.as_bytes(),
                "unexpected KeyPackage device identity"
            );
            if let Some(expiry) = expires_at {
                ensure!(
                    expiry > SystemTime::now().duration_since(UNIX_EPOCH)?.as_secs(),
                    "device binding expired"
                );
                ensure!(
                    expiry <= peer.life_time().not_after(),
                    "device binding outlives MLS KeyPackage"
                );
            }
            let config = MlsGroupCreateConfig::builder()
                .ciphersuite(SUITE)
                .use_ratchet_tree_extension(true)
                .build();
            let mut session = MlsGroup::new(provider, signer, &config, credential.clone())?;
            let (_, welcome, _) = session.add_members(provider, signer, &[peer])?;
            session.merge_pending_commit(provider)?;
            let welcome = write_wire(welcome)?;
            let group_id = STANDARD.encode(session.group_id().as_slice());
            ensure!(
                !groups.contains_key(&group_id),
                "MLS group ID already exists"
            );
            groups.insert(group_id.clone(), GroupBinding {
                conversation,
                transcript_hash: transcript_hash.unwrap_or_default(),
                policy_revision: policy_revision.unwrap_or_default(),
            });
            Ok(json!({ "welcome": welcome, "group_id": group_id }))
        }
        Command::Join {
            conversation,
            welcome,
            group_id,
            peer_identity,
            transcript_hash,
            policy_revision,
        } => {
            validate_conversation(&conversation)?;
            validate_policy_binding(&transcript_hash, policy_revision)?;
            let MlsMessageBodyIn::Welcome(welcome) = read_wire(&welcome)?.extract() else {
                bail!("expected MLS Welcome");
            };
            let config = MlsGroupJoinConfig::builder()
                .use_ratchet_tree_extension(true)
                .build();
            let staged = StagedWelcome::new_from_welcome(provider, &config, welcome, None)?;
            ensure!(
                staged.group_context().ciphersuite() == SUITE,
                "ciphersuite mismatch"
            );
            ensure!(
                STANDARD.encode(staged.group_context().group_id().as_slice()) == group_id,
                "unexpected Welcome group ID"
            );
            let sender = staged.welcome_sender()?.credential();
            ensure!(
                sender.credential_type() == CredentialType::Basic
                    && sender.serialized_content() == peer_identity.as_bytes(),
                "unexpected Welcome sender identity"
            );
            ensure!(
                staged.members().count() == 2,
                "expected a two-device conversation"
            );
            ensure!(
                !groups.contains_key(&group_id),
                "MLS group ID already exists"
            );
            staged.into_group(provider)?;
            groups.insert(group_id, GroupBinding { conversation, transcript_hash, policy_revision });
            Ok(json!({}))
        }
        Command::BindGroup { conversation, group_id, transcript_hash, policy_revision } => {
            validate_conversation(&conversation)?;
            validate_policy_binding(&transcript_hash, policy_revision)?;
            let binding = groups.get_mut(&group_id).context("MLS group is not initialized")?;
            ensure!(binding.conversation == conversation, "MLS group is not bound to this conversation");
            ensure!(binding.transcript_hash.is_empty() ||
                (binding.transcript_hash == transcript_hash && binding.policy_revision == policy_revision),
                "MLS group is already bound to a different policy");
            binding.transcript_hash = transcript_hash;
            binding.policy_revision = policy_revision;
            Ok(json!({}))
        }
        Command::Send {
            conversation,
            group_id,
            message,
            transcript_hash,
            policy_revision,
            text,
        } => {
            validate_policy_binding(&transcript_hash, policy_revision)?;
            let mut session = load_policy_group(provider, groups, &conversation, group_id.as_deref(), &transcript_hash, policy_revision)?;
            session.set_aad(binding(
                &conversation,
                &message,
                &transcript_hash,
                policy_revision,
            )?);
            let ciphertext = session.create_message(provider, signer, text.as_bytes())?;
            Ok(json!({ "ciphertext": write_wire(ciphertext)? }))
        }
        Command::Receive {
            conversation,
            group_id,
            message,
            transcript_hash,
            policy_revision,
            sender,
            ciphertext,
        } => {
            validate_policy_binding(&transcript_hash, policy_revision)?;
            let mut session = load_policy_group(provider, groups, &conversation, group_id.as_deref(), &transcript_hash, policy_revision)?;
            let MlsMessageBodyIn::PrivateMessage(ciphertext) = read_wire(&ciphertext)?.extract()
            else {
                bail!("expected MLS PrivateMessage");
            };
            ensure!(
                ciphertext.content_type() == ContentType::Application,
                "expected application content"
            );
            let aad = binding(&conversation, &message, &transcript_hash, policy_revision)?;
            // Check before processing so mismatched outer routing cannot consume the message.
            ensure!(
                ciphertext.aad() == aad,
                "invalid conversation or message binding"
            );
            let processed = session.process_message(provider, ciphertext)?;
            ensure!(processed.aad() == aad, "invalid authenticated binding");
            ensure!(
                processed.credential().credential_type() == CredentialType::Basic
                    && processed.credential().serialized_content() == sender.as_bytes(),
                "unexpected MLS sender"
            );
            let ProcessedMessageContent::ApplicationMessage(text) = processed.into_content() else {
                bail!("expected MLS application message");
            };
            Ok(json!({ "text": String::from_utf8(text.into_bytes())? }))
        }
    }
}
