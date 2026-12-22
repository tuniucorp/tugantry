use crate::{
    adapters::secure_directory,
    model::{CONNECTOR_VERSION, FRP_VERSION},
};
use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::{
    fs::{self, File, OpenOptions},
    io::{self, BufRead, BufReader, Read, Write},
    path::{Path, PathBuf},
    sync::{
        Mutex,
        atomic::{AtomicBool, Ordering},
    },
};
use uuid::Uuid;
use zip::{CompressionMethod, ZipWriter, write::SimpleFileOptions};

const MAX_BYTES: u64 = 1024 * 1024;
const MAX_FILES: usize = 4;

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "snake_case")]
pub(crate) enum Event {
    ApplicationStarted,
    DeviceAuthorizationStarted,
    DeviceAuthorized,
    LeaseRequested,
    LeaseGranted,
    FilesAdapterReady,
    BrowserAdapterReady,
    TunnelConnected,
    TunnelExited,
    ConnectionFailed,
    ApplicationStopped,
    BrowserRequestFailed { status: u16, elapsed_ms: u64 },
}

#[derive(Deserialize, Serialize)]
struct Entry {
    at: DateTime<Utc>,
    event: Event,
}

pub(crate) struct Diagnostics {
    root: PathBuf,
    journal: Mutex<()>,
    incomplete: AtomicBool,
}

impl Diagnostics {
    pub fn new(root: PathBuf) -> Self {
        Self {
            root,
            journal: Mutex::new(()),
            incomplete: AtomicBool::new(false),
        }
    }

    fn journal_path(&self, index: usize) -> PathBuf {
        self.root.join(format!("connector.{index}.ndjson"))
    }

    pub fn record(&self, event: Event) {
        if self
            .append(Entry {
                at: Utc::now(),
                event,
            })
            .is_err()
        {
            self.incomplete.store(true, Ordering::Relaxed);
        }
    }

    fn append(&self, entry: Entry) -> io::Result<()> {
        let _guard = self
            .journal
            .lock()
            .map_err(|_| io::Error::other("journal unavailable"))?;
        secure_directory(&self.root).map_err(io::Error::other)?;
        let cutoff = entry.at - chrono::Duration::days(7);
        let mut sizes = [0; MAX_FILES];
        for (index, size) in sizes.iter_mut().enumerate() {
            let path = self.journal_path(index);
            let Some(meta) = journal_metadata(&path)? else {
                continue;
            };
            if DateTime::<Utc>::from(meta.modified()?) < cutoff {
                fs::remove_file(path)?;
            } else {
                *size = meta.len();
            }
        }

        let mut record = serde_json::to_vec(&entry)?;
        record.push(b'\n');
        if sizes[0] + record.len() as u64 > MAX_BYTES {
            if sizes[MAX_FILES - 1] != 0 {
                fs::remove_file(self.journal_path(MAX_FILES - 1))?;
            }
            for index in (0..MAX_FILES - 1).rev() {
                if sizes[index] != 0 {
                    fs::rename(self.journal_path(index), self.journal_path(index + 1))?;
                }
            }
        }
        let mut options = private_file();
        options.create(true).append(true);
        let mut file = regular_file(&mut options, &self.journal_path(0))?;
        file.write_all(&record)
    }

    pub fn export(&self) -> io::Result<Export> {
        secure_directory(&self.root).map_err(io::Error::other)?;
        let folder = self.root.join("Exports");
        secure_directory(&folder).map_err(io::Error::other)?;
        let now = Utc::now();
        let (entries, mut partial) = self.snapshot(now);
        partial |= self.incomplete.load(Ordering::Relaxed);
        let filename = format!(
            "TuGantry-Diagnostics-{}-{}.zip",
            now.format("%Y%m%d-%H%M%S"),
            Uuid::new_v4().simple()
        );
        let path = folder.join(&filename);
        let temporary = folder.join(format!(".{filename}.partial"));
        let file = private_file()
            .write(true)
            .create_new(true)
            .open(&temporary)?;
        let result = (|| -> io::Result<()> {
            let mut zip = ZipWriter::new(file);
            let options = SimpleFileOptions::default()
                .compression_method(CompressionMethod::Deflated)
                .unix_permissions(0o600);
            zip.start_file("summary.json", options)?;
            serde_json::to_writer_pretty(
                &mut zip,
                &json!({
                    "version": CONNECTOR_VERSION,
                    "frpVersion": FRP_VERSION,
                    "platform": std::env::consts::OS,
                    "architecture": std::env::consts::ARCH,
                    "exportedAt": now,
                    "retentionDays": 7,
                    "records": entries.len(),
                    "partial": partial,
                }),
            )?;
            zip.start_file("connector.ndjson", options)?;
            for entry in entries {
                serde_json::to_writer(&mut zip, &entry)?;
                zip.write_all(b"\n")?;
            }
            zip.finish()?.sync_all()?;
            fs::rename(&temporary, &path)
        })();
        if result.is_err() {
            let _ = fs::remove_file(&temporary);
        }
        result?;
        Ok(Export { path, partial })
    }

    fn snapshot(&self, now: DateTime<Utc>) -> (Vec<Entry>, bool) {
        let Ok(_guard) = self.journal.lock() else {
            return (Vec::new(), true);
        };
        let cutoff = now - chrono::Duration::days(7);
        let mut entries = Vec::new();
        let mut partial = false;
        for index in (0..MAX_FILES).rev() {
            let path = self.journal_path(index);
            match journal_metadata(&path) {
                Ok(None) => continue,
                Ok(Some(meta)) if meta.len() <= MAX_BYTES => {}
                _ => {
                    partial = true;
                    continue;
                }
            }
            let Ok(file) = regular_file(private_file().read(true), &path) else {
                partial = true;
                continue;
            };
            let reader = BufReader::new(file.take(MAX_BYTES));
            for row in reader.lines() {
                match row
                    .ok()
                    .and_then(|row| serde_json::from_str::<Entry>(&row).ok())
                {
                    Some(entry) if entry.at >= cutoff && entry.at <= now => entries.push(entry),
                    Some(_) => {}
                    None => partial = true,
                }
            }
        }
        (entries, partial)
    }
}

pub(crate) struct Export {
    pub path: PathBuf,
    pub partial: bool,
}

fn journal_metadata(path: &Path) -> io::Result<Option<fs::Metadata>> {
    match fs::symlink_metadata(path) {
        Ok(meta) if meta.is_file() => Ok(Some(meta)),
        Err(error) if error.kind() == io::ErrorKind::NotFound => Ok(None),
        Err(error) => Err(error),
        _ => Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "invalid journal",
        )),
    }
}

fn regular_file(options: &mut OpenOptions, path: &Path) -> io::Result<File> {
    let file = options.open(path)?;
    let meta = file.metadata()?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::MetadataExt;
        if meta.nlink() != 1 {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "invalid journal",
            ));
        }
    }
    if !meta.is_file() {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "invalid journal",
        ));
    }
    Ok(file)
}

fn private_file() -> OpenOptions {
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        let mut options = OpenOptions::new();
        options
            .mode(0o600)
            .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
        options
    }
    #[cfg(not(unix))]
    {
        OpenOptions::new()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn zip_contains_only_recent_validated_events_and_works_offline() {
        let path = std::env::temp_dir().join(format!("tugantry-diagnostics-{}", Uuid::new_v4()));
        let diagnostics = Diagnostics::new(path.clone());
        let empty = diagnostics.export().unwrap();
        assert!(empty.path.is_file());
        assert!(!empty.partial);
        diagnostics
            .append(Entry {
                at: Utc::now() - chrono::Duration::days(8),
                event: Event::ApplicationStopped,
            })
            .unwrap();
        diagnostics.record(Event::BrowserRequestFailed {
            status: 409,
            elapsed_ms: 3,
        });
        // The exported snapshot is revalidated even if a stored file was edited.
        OpenOptions::new()
            .append(true)
            .open(diagnostics.journal_path(0))
            .unwrap()
            .write_all(b"{\"token\":\"private-test-value\"}\n")
            .unwrap();
        let report = diagnostics.export().unwrap();
        assert!(report.partial);
        let mut archive = zip::ZipArchive::new(File::open(report.path).unwrap()).unwrap();
        assert_eq!(archive.len(), 2);
        let summary: serde_json::Value =
            serde_json::from_reader(archive.by_name("summary.json").unwrap()).unwrap();
        assert_eq!(summary["version"], CONNECTOR_VERSION);
        assert_eq!(summary["records"], 1);
        let mut events = String::new();
        archive
            .by_name("connector.ndjson")
            .unwrap()
            .read_to_string(&mut events)
            .unwrap();
        assert!(events.contains("browser_request_failed"));
        assert!(!events.contains("application_stopped"));
        assert!(!events.contains("private-test-value"));
        fs::remove_dir_all(path).unwrap();
    }
}
