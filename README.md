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

If the model cannot load, calls continue without the filter.

## Settings

All settings are environment variables. None is required. They are read at start, so a change needs
a restart, and a restart ends active calls. A value that is not valid is ignored: the log says
`noise filter setting ignored` and the default is used.

| Variable | Default | What it does |
|---|---|---|
| [`SIP_DENOISE`](#sip_denoise) | `true` | Turns noise removal on or off |
| [`SIP_DENOISE_PER_NUMBER`](#sip_denoise_per_number) | `false` | Filters only the numbers you choose |
| [`SIP_DENOISE_MAX_CALLS`](#sip_denoise_max_calls) | `0` (no cap) | How many callers are filtered at once |
| [`SIP_DEREVERB`](#sip_dereverb) | `false` | Also removes room reverb |
| [`SIP_DENOISE_ATTN_LIMIT_DB`](#sip_denoise_attn_limit_db) | `0` (no cap) | The most the noise is lowered, in dB |
| [`SIP_DENOISE_MAX_LOAD`](#sip_denoise_max_load-and-sip_denoise_pause) | `80` | How busy the filter may get before it pauses, in percent |
| [`SIP_DENOISE_PAUSE`](#sip_denoise_max_load-and-sip_denoise_pause) | `10s` | How long that pause lasts |
| [`SIP_MIXER_INPUT_FRAMES`](#sip_mixer_input_frames) | `5` | Size of the buffer for audio going to the phone |

Example for a small server with callers on poor networks:

```yaml
    environment:
      SIP_DENOISE_MAX_CALLS: "1"
      SIP_DEREVERB: "true"
      SIP_MIXER_INPUT_FRAMES: "15"
```

### `SIP_DENOISE`

`true` filters calls. `false` turns off noise and reverb removal, and the model is not loaded.
`SIP_MIXER_INPUT_FRAMES` keeps working.

### `SIP_DENOISE_PER_NUMBER`

`false` filters every call. `true` filters only calls that have LiveKit's `krisp_enabled` field set
to `true`. This build does not use Krisp; it reuses the field as a switch. Set it on:

- the inbound trunk, for all calls to its numbers
- the dispatch rule, for calls that match it
- the `CreateSIPParticipant` request, for one outbound call

After this variable is on, you change the field in LiveKit without a restart. It applies to the next
call.

### `SIP_DENOISE_MAX_CALLS`

Each filtered caller costs CPU: about a third of a core on a small cloud server. With a cap, callers
above it are connected without the filter, for their whole call. Without a cap, too many callers
overload the CPU, and the filter pauses for all of them.

It counts callers, not rooms: two phones in one room are two. To choose a value, make one call, read
`avgHopMs` in the log line `noise filter closed`, and allow about `8 / avgHopMs` callers per core.
For example, 3.4 ms gives 2 per core with nothing to spare, so 1 is the safe value on a one-core
server.

### `SIP_DEREVERB`

`true` helps callers in empty rooms, bathrooms or on speakerphone. It adds almost no CPU and no
delay. It slightly lowers quality for callers without reverb, so it is off by default. See
[Room reverb](#room-reverb) for measurements. It needs `SIP_DENOISE`.

### `SIP_DENOISE_ATTN_LIMIT_DB`

By default noise is removed as far as the model can. If voices sound muffled or processed, set a
limit: `15` keeps a little background noise and sounds more natural. A lower number keeps more noise.
It limits reverb removal as well.

### `SIP_DENOISE_MAX_LOAD` and `SIP_DENOISE_PAUSE`

The filter has 10 ms to clean each 10 ms of audio. When a call's average goes above `MAX_LOAD`
percent of that, the filter leaves that call for `PAUSE`, then tries again. The call goes on with its
noise instead of late audio.

- `SIP_DENOISE_MAX_LOAD`: `10` to `100`. Lower it if other programs on the server need the CPU.
- `SIP_DENOISE_PAUSE`: `1s` or more, such as `30s` or `1m`. Raise it if the noise keeps going and
  coming back.

If you see `noise filter paused` in the log, set `SIP_DENOISE_MAX_CALLS` first.

### `SIP_MIXER_INPUT_FRAMES`

This is not part of the filter. It is the buffer for audio going from the room to the phone, which
LiveKit SIP fixes at 5 frames. One frame is 20 ms. Playback starts when the buffer is just over half
full.

| Value | Buffer | Playback starts after | Use it when |
|---|---|---|---|
| `5` | 100 ms | 60 ms | Networks are good |
| `15` | 300 ms | 160 ms | The phone hears choppy audio because someone in the room has an unstable network |

A larger buffer means less choppy audio and more delay. Values above 100 are ignored.

### Already in LiveKit SIP

Set these in `config.yaml`, not here: `codecs`, `enable_jitter_buffer`, `media_timeout`,
`max_active_calls`, `max_cpu_utilization`, `audio_dtmf`.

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
  of a core. `SIP_DENOISE_MAX_CALLS` keeps it in bounds.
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
