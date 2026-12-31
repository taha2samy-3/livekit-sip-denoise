# livekit-sip-denoise

[LiveKit SIP](https://github.com/livekit/sip) with background noise removal for self-hosted
deployments. LiveKit's own noise cancellation needs LiveKit Cloud; this build runs a free model on
your CPU instead.

Each caller's audio is cleaned before it enters the room, so agents, recordings and other callers
all hear the clean version. It works for inbound and outbound calls.

```
phone ──► livekit-sip ──► noise filter ──► LiveKit room
phone ◄── livekit-sip ◄─────────────────── LiveKit room
```

This is an unofficial build, not affiliated with LiveKit, Inc.

## Use it

Replace the image. Your `config.yaml` stays the same:

```yaml
services:
  sip:
    image: ghcr.io/taha2samy-3/livekit-sip-denoise:v1.30.0-denoise
    network_mode: host
    volumes:
      - ./config.yaml:/sip/config.yaml:ro
```

The log says `noise filter is on` at start, and `noise filter closed` with timings after each call.

| Variable | Default | Meaning |
|---|---|---|
| `SIP_DENOISE` | `true` | `false` turns the filter off |
| `SIP_DEREVERB` | `false` | `true` also removes room reverb, for callers in empty rooms or on speakerphone |
| `SIP_DENOISE_ATTN_LIMIT_DB` | none | Lowers noise by at most this many dB. Try `15` if voices sound processed |
| `SIP_MIXER_INPUT_FRAMES` | `5` | Room-to-phone buffer in 20 ms frames. `15` helps when a caller's network is unstable and adds about 100 ms of delay |

If the model cannot load, calls continue without the filter. If the CPU cannot keep up, the filter
pauses for 10 seconds instead of delaying the call.

## Which filter, and why

The model is [DPDFNet](https://github.com/ceva-ip/DPDFNet) `dpdfnet2_8khz` (Apache 2.0). It was
trained for 8 kHz audio, the bandwidth of a normal phone call.

Measured on 42 noisy clips: 3 LibriSpeech speakers mixed with 7 noises from
[MS-SNSD](https://github.com/microsoft/MS-SNSD), at 0 and 10 dB SNR, passed through G.711 µ-law.
PESQ (narrowband) rates speech quality; higher is better.

| Filter | PESQ, loud noise (0 dB) | PESQ, moderate noise (10 dB) |
|---|---|---|
| None | 1.36 | 1.81 |
| GTCRN | 1.78 | 2.33 |
| RNNoise | 1.82 | 2.51 |
| DPDFNet 16 kHz | 2.07 | 2.77 |
| **DPDFNet 8 kHz** | **2.25** | **3.07** |

This is a small test; treat the numbers as a ranking, not as what you will get on your calls.

## Room reverb

The model was trained with reverberant speech, so it already lowers reverb. `SIP_DEREVERB=true`
adds a step before it: weighted prediction error (WPE), which learns how the room repeats the voice
and subtracts it. It uses no second model and adds no delay.

Measured on 3 LibriSpeech speakers in 6 rooms, with impulse responses recorded in real rooms (MIT
survey), through G.711 µ-law. PESQ against the dry voice; higher is better.

| Setting | Reverb only | Reverb and noise (15 dB SNR) | Speech without reverb |
|---|---|---|---|
| No filter | 2.49 | 2.16 | 4.28 |
| `SIP_DENOISE` | 2.63 | 2.59 | 4.27 |
| `SIP_DENOISE` and `SIP_DEREVERB` | **2.83** | **2.73** | 4.16 |

It learns the room while the caller talks. It lowers reverb; it does not make a
bathroom sound like a studio. Moving closer to the microphone still helps more.

## Limits

- It adds about 55 ms of delay.
- It costs a noticeable share of a CPU core per caller. Check `avgHopMs` in the log: 1 ms means 10%
  of a core.
- The output is phone bandwidth (up to 4 kHz). For G.722 wideband calls, that is a loss: turn the
  filter off.
- It is built for noise. Other people speaking near the phone are lowered only partly.
- It cannot repair audio lost on the network. Choppy sound needs a better connection or a larger
  `SIP_MIXER_INPUT_FRAMES`.
- Music and tones sent as audio are treated as noise. Keypad digits sent the usual way (RFC 4733)
  are not affected.

## How it is built

The repository holds only the filter ([`denoise/`](denoise)) and a small
[patch](patches/livekit-sip.patch) for LiveKit SIP. The [workflow](.github/workflows/image.yaml)
takes the latest LiveKit SIP release, applies the patch, runs the tests and publishes the image. It
runs weekly; if a new release no longer fits the patch, the build fails and the last image stays.

To build locally:

```bash
docker build --build-arg SIP_VERSION=v1.30.0 -t livekit-sip-denoise .
```

## License

Apache 2.0. See [NOTICE](NOTICE) for the components and their licenses.
