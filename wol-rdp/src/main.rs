use std::future::Future;
use std::net::SocketAddr;
use std::time::{Duration, Instant};

use ironrdp_async::{NetworkClient, connect_begin, connect_finalize, mark_as_upgraded};
use ironrdp_connector::sspi::generator::NetworkRequest;
use ironrdp_connector::{ClientConnector, ConnectorResult, Credentials, DesktopSize, ServerName};
use ironrdp_pdu::gcc::KeyboardType;
use ironrdp_pdu::rdp::capability_sets::MajorPlatformType;
use ironrdp_pdu::rdp::client_info::{PerformanceFlags, TimezoneInfo};
use ironrdp_tokio::TokioFramed;

/// Headless login: NLA never needs the MS-RDPBCGR network-location fetch, so refuse
/// it rather than dragging reqwest into a binary destined for a router.
struct NoNetworkClient;

impl NetworkClient for NoNetworkClient {
    fn send(&mut self, _network_request: &NetworkRequest) -> impl Future<Output = ConnectorResult<Vec<u8>>> {
        async { Err(ironrdp_connector::general_err!("network location fetch is not supported")) }
    }
}

fn die(code: i32, msg: &str) -> ! {
    eprintln!("[wol-rdp-login] {msg}");
    std::process::exit(code)
}

fn usage() {
    println!("headless RDP login to create/revive a user session");
    println!("usage: wol-rdp-login --host IP [--port 3389] --user USER (--pass P | --pass-file PATH)");
    println!("                     [--domain D] [--wait SECS] [--hold SECS, default 10] [--no-nla]");
    println!("exit: 0 session ensured, 1 port wait timeout, 2 connect/auth failure");
}

fn val(argv: &[String], i: &mut usize) -> String {
    *i += 1;
    if *i < argv.len() {
        argv[*i].clone()
    } else {
        die(2, "missing value for option")
    }
}

# [tokio::main]
async fn main() {
    let mut host = String::new();
    let mut port: u16 = 3389;
    let mut user = String::new();
    let mut pass: Option<String> = None;
    let mut pass_file: Option<String> = None;
    let mut domain = String::new();
    let mut wait: u64 = 0;
    let mut hold: u64 = 10;
    let mut nla = true;

    let argv: Vec<String> = std::env::args().collect();
    let mut i = 0usize;
    while i + 1 < argv.len() {
        i += 1;
        match argv[i].as_str() {
            "--host" => host = val(&argv, &mut i),
            "--port" => port = val(&argv, &mut i).parse().unwrap_or(3389),
            "--user" => user = val(&argv, &mut i),
            "--pass" => pass = Some(val(&argv, &mut i)),
            "--pass-file" => pass_file = Some(val(&argv, &mut i)),
            "--domain" => domain = val(&argv, &mut i),
            "--wait" => wait = val(&argv, &mut i).parse().unwrap_or(0),
            "--hold" => hold = val(&argv, &mut i).parse().unwrap_or(10),
            "--nla" => nla = true,
            "--no-nla" => nla = false,
            "--help" | "-h" => { usage(); std::process::exit(0); }
            other => die(2, &format!("unknown option {other}")),
        }
    }

    if host.is_empty() || user.is_empty() {
        usage();
        die(2, "--host and --user are required");
    }

    let password = if let Some(pf) = &pass_file {
        let raw = std::fs::read_to_string(pf)
            .unwrap_or_else(|e| die(2, &format!("cannot read pass file: {e}")));
        let _ = std::fs::remove_file(pf);
        raw.trim_end_matches(['\r', '\n']).to_string()
    } else if let Some(p) = &pass {
        p.clone()
    } else {
        die(2, "no password (--pass or --pass-file)")
    };

    let target = format!("{host}:{port}");
    if wait > 0 {
        println!("[wol-rdp-login] waiting up to {wait}s for {target}");
        let deadline = Instant::now() + Duration::from_secs(wait);
        loop {
            if tokio::net::TcpStream::connect(&target).await.is_ok() {
                break;
            }
            if Instant::now() >= deadline {
                die(1, "TIMEOUT waiting for RDP port");
            }
            tokio::time::sleep(Duration::from_secs(2)).await;
        }
    }

    // Advertise a realistic bitmap/codec capability set. Declaring no bitmap caps at all made
    // Win11 fall back to RemoteFX guest mode and immediately tear the GFX channels down, and the
    // logon then failed server-side (WinlogonStatus 0x9, LSM error 0x800708CA). Empty config =
    // the library default, which is RemoteFx, same as the official client.
    let codecs = ironrdp_pdu::rdp::capability_sets::client_codecs_capabilities(&[])
        .unwrap_or_else(|e| die(2, &format!("codec capabilities: {e}")));

    let config = ironrdp_connector::Config {
        credentials: Credentials::UsernamePassword {
            username: user.clone(),
            password,
        },
        domain: if domain.is_empty() { None } else { Some(domain.clone()) },
        enable_tls: !nla,
        enable_credssp: nla,
        keyboard_type: KeyboardType::IbmEnhanced,
        keyboard_subtype: 0,
        keyboard_layout: 0,
        keyboard_functional_keys_count: 12,
        ime_file_name: String::new(),
        dig_product_id: String::new(),
        desktop_size: DesktopSize { width: 1280, height: 720 },
        desktop_scale_factor: 0,
        bitmap: Some(ironrdp_connector::BitmapConfig {
            color_depth: 32,
            lossy_compression: true,
            codecs,
        }),
        // a zero build makes the server classify us as "RDP 7.1 or lower" with OS type (0,0)
        client_build: 26100,
        client_name: "WOL-RDP-LOGIN".to_string(),
        client_dir: String::new(),
        platform: MajorPlatformType::WINDOWS,
        hardware_id: None,
        license_cache: None,
        enable_server_pointer: false,
        autologon: false,
        enable_audio_playback: false,
        request_data: None,
        pointer_software_rendering: false,
        multitransport_flags: None,
        compression_type: None,
        performance_flags: PerformanceFlags::default(),
        timezone_info: TimezoneInfo::default(),
        alternate_shell: String::new(),
        work_dir: String::new(),
    };

    let tcp = match tokio::net::TcpStream::connect(&target).await {
        Ok(t) => t,
        Err(e) => die(2, &format!("tcp connect failed: {e}")),
    };
    let client_addr: SocketAddr = tcp.local_addr().unwrap_or_else(|_| die(2, "no local addr"));

    let server_name = ServerName::new(host.clone());
    let mut connector = ClientConnector::new(config, client_addr);
    let mut framed = TokioFramed::new(tcp);

    let started = Instant::now();
    let host2 = host.clone();
    // The overall budget must cover the hold window too: Windows can take 40 s to
    // finish session arbitration on a cold logon, and a fixed cap shorter than --hold
    // aborts the run right after a successful logon and drops the session.
    let budget = Duration::from_secs(hold + 150);
    let outcome = tokio::time::timeout(budget, async move {
        let should_upgrade = connect_begin(&mut framed, &mut connector).await?;
        let (stream, leftover) = framed.into_inner();
        let (tls, cert) = ironrdp_tls::upgrade(stream, &host2)
            .await
            .map_err(|e| ironrdp_connector::custom_err!("TLS upgrade", e))?;
        let upgraded = mark_as_upgraded(should_upgrade, &mut connector);
        let pub_key = ironrdp_tls::extract_tls_server_public_key(&cert)
            .ok_or_else(|| ironrdp_connector::general_err!("no TLS server public key"))?
            .to_vec();
        let mut framed2 = TokioFramed::new_with_leftover(tls, leftover);
        let _result = connect_finalize(
            upgraded,
            connector,
            &mut framed2,
            &mut NoNetworkClient,
            server_name,
            pub_key,
            None,
        )
        .await?;
        // keep the session alive briefly, then drop the socket: the server leaves the
        // user session Disconnected, which is exactly what the scheduled-task launcher needs
        // Drain everything the server sends for the hold window. After activation the
        // server starts emitting display output; a client that never reads fills the TCP
        // window, which stalls the server display subsystem and therefore Winlogon, so the
        // session gets logged on only when we hang up and the shell never starts. We do not
        // decode or respond to anything here: reading is enough.
        let mut frames: u64 = 0;
        let mut fast_path: u64 = 0;
        let mut bytes: u64 = 0;
        let pump_until = Instant::now() + Duration::from_secs(hold);
        loop {
            let left = pump_until.saturating_duration_since(Instant::now());
            if left.is_zero() {
                break;
            }
            match tokio::time::timeout(left, framed2.read_pdu()).await {
                Ok(Ok((action, data))) => {
                    frames += 1;
                    bytes += data.len() as u64;
                    if action == ironrdp_pdu::Action::FastPath && !data.is_empty() {
                        fast_path += 1;
                    }
                }
                Ok(Err(e)) => {
                    println!("[wol-rdp-login] pump stopped: {e}");
                    break;
                }
                Err(_) => break,
            }
        }
        println!(
            "[wol-rdp-login] pumped {frames} PDUs / {bytes} bytes ({fast_path} fast-path) in {}ms",
            started.elapsed().as_millis()
        );
        Ok::<(), ironrdp_connector::ConnectorError>(())
    })
    .await;

    if let Err(e) = outcome {
        die(2, &format!("FAILED after {}ms: {e:?}", started.elapsed().as_millis()));
    }
    println!("[wol-rdp-login] SESSION READY on {target} (nla={nla}, {}ms)", started.elapsed().as_millis());
    println!("[wol-rdp-login] result=0");
}