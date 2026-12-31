# livekit-sip-denoise

[LiveKit SIP](https://github.com/livekit/sip) with background noise removal for self-hosted
deployments. LiveKit's own noise cancellation needs LiveKit Cloud; this build runs free models on
your CPU instead. You choose how much CPU to spend: about 2% of a core per caller, or up to a third
of a core for the cleanest voice.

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

The log says `noise filter is on` with the settings at start, and `noise filter closed` after each
call.

If a model cannot load, calls continue with the light one, or without the filter.

## Settings

All settings are environment variables. None is required. They are read at start, so a change needs
a restart, and a restart ends active calls. A value that is not valid is ignored: the log says
`noise filter setting ignored` and the default is used.

| Variable | Default | What it does |
|---|---|---|
| [`SIP_DENOISE`](#sip_denoise) | `true` | Turns noise removal on or off |
| [`SIP_DENOISE_MODE`](#sip_denoise_mode) | `light` | How much CPU to spend on quality: `light`, `balanced` or `full` |
| [`SIP_DENOISE_PER_NUMBER`](#sip_denoise_per_number) | `false` | Filters only the numbers you choose |
| [`SIP_DENOISE_MAX_CALLS`](#sip_denoise_max_calls) | `0` (no cap) | How many callers may use the large model at once |
| [`SIP_DEREVERB`](#sip_dereverb) | `false` | Also removes room reverb |
| [`SIP_DENOISE_ATTN_LIMIT_DB`](#sip_denoise_attn_limit_db) | `0` (no cap) | The most the noise is lowered, in dB |
| [`SIP_DENOISE_MAX_LOAD`](#sip_denoise_max_load-and-sip_denoise_pause) | `80` | How busy the large model may get before it pauses, in percent |
| [`SIP_DENOISE_PAUSE`](#sip_denoise_max_load-and-sip_denoise_pause) | `10s` | How long that pause lasts |
| [`SIP_MIXER_INPUT_FRAMES`](#sip_mixer_input_frames) | `5` | Size of the buffer for audio going to the phone |

Example for a small server that has CPU to spare for one large-model caller, with callers on poor
networks:

```yaml
    environment:
      SIP_DENOISE_MODE: "balanced"
      SIP_DENOISE_MAX_CALLS: "1"
      SIP_DEREVERB: "true"
      SIP_MIXER_INPUT_FRAMES: "15"
```

### `SIP_DENOISE`

`true` filters calls. `false` turns off noise and reverb removal, and no model is loaded.
`SIP_MIXER_INPUT_FRAMES` keeps working.

### `SIP_DENOISE_MODE`

There are two models: RNNoise, which is small, and DPDFNet, which is large and cleaner.

| Mode | What runs | CPU per caller | Speech quality in a noisy call (PESQ) |
|---|---|---|---|
| no filter | nothing | 0 | 1.89 |
| `light` | the small model | about 2% of a core | 2.83 |
| `balanced` | the large model while the caller speaks, the small one in between | about 17% | 3.16 |
| `full` | the large model all the time | about 34% | 3.38 |

- `light` is the default. It fits any server.
- `balanced` costs about half of `full`, because people in a call listen about half of the time. A
  caller who never stops talking, or loud voices in the background, bring it up to the cost of
  `full`.
- `full` is for a server with CPU to spare.

The CPU is for one core of a small cloud server, and the quality is from the
[conversation test](#a-call-with-pauses).

### `SIP_DENOISE_PER_NUMBER`

`false` filters every call. `true` filters only calls that have LiveKit's `krisp_enabled` field set
to `true`. This build does not use Krisp; it reuses the field as a switch. Set it on:

- the inbound trunk, for all calls to its numbers
- the dispatch rule, for calls that match it
- the `CreateSIPParticipant` request, for one outbound call

After this variable is on, you change the field in LiveKit without a restart. It applies to the next
call.

### `SIP_DENOISE_MAX_CALLS`

This is for `balanced` and `full`. It caps how many callers use the large model. Callers above the
cap get the small model for their whole call, so everyone is filtered. Without a cap, too many
callers overload the CPU, and the large model pauses for all of them.

It counts callers, not rooms: two phones in one room are two. To choose a value, make one call in
`full` mode, read `avgHopMs` in the log line `noise filter closed`, and allow about `8 / avgHopMs`
callers per core. For example, 3.4 ms gives 2 per core with nothing to spare, so 1 is the safe value
on a one-core server.

### `SIP_DEREVERB`

`true` helps callers in empty rooms, bathrooms or on speakerphone. It works in every mode, costs
about 0.5% of a core per caller and adds 10 ms of delay. It slightly lowers quality for callers
without reverb, so it is off by default. It needs `SIP_DENOISE`.

It works best with the large model. The small model was not made for reverb, and lowers quality a
little for a caller who has reverb and no noise. If echoing rooms are your main problem, use
`balanced` or `full`. See [Room reverb](#room-reverb) for measurements.

### `SIP_DENOISE_ATTN_LIMIT_DB`

By default noise is removed as far as the models can. If voices sound muffled or processed, set a
limit: `15` keeps a little background noise and sounds more natural. A lower number keeps more noise.

### `SIP_DENOISE_MAX_LOAD` and `SIP_DENOISE_PAUSE`

These are for `balanced` and `full`. The large model has 10 ms to clean each 10 ms of audio. When a
call's average goes above `MAX_LOAD` percent of that, the small model takes over that call for
`PAUSE`, then the large one tries again. The caller hears a little more noise instead of late audio.

- `SIP_DENOISE_MAX_LOAD`: `10` to `100`. Lower it if other programs on the server need the CPU.
- `SIP_DENOISE_PAUSE`: `1s` or more, such as `30s` or `1m`. Raise it if the noise keeps going and
  coming back.

If you see `noise filter paused the large model` in the log, set `SIP_DENOISE_MAX_CALLS` first.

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

## Measurements

Everything that was tried is here, including what was not chosen. These are small tests; treat the
numbers as a ranking, not as what you will get on your calls. PESQ (narrowband) rates speech quality
against the clean recording, from about 1 to 4.5; higher is better.

### Which models, and why

42 noisy clips: 3 LibriSpeech speakers mixed with 7 noises from
[MS-SNSD](https://github.com/microsoft/MS-SNSD), at 0 dB (loud noise) and 10 dB (moderate noise),
passed through G.711 µ-law. CPU is the share of one laptop core for one caller, run from a Python
script, so compare it only within this table.

| Model | PESQ, 0 dB | PESQ, 10 dB | CPU | |
|---|---|---|---|---|
| None | 1.36 | 1.81 | 0 | |
| [FastEnhancer](https://github.com/aask1357/fastenhancer) T | 1.59 | 1.94 | 5% | |
| [RNNoise](https://github.com/xiph/rnnoise) 0.2 | 1.59 | 2.37 | 1.6% | |
| FastEnhancer B | 1.69 | 2.25 | 8% | |
| [UL-UNAS](https://github.com/Xiaobin-Rong/ul-unas) | 1.74 | 2.04 | 21% | |
| FastEnhancer S | 1.75 | 2.26 | 10% | |
| FastEnhancer M | 1.77 | 2.40 | 27% | |
| [GTCRN](https://github.com/Xiaobin-Rong/gtcrn) | 1.78 | 2.33 | 15% | |
| **RNNoise, newer small model** | **1.79** | **2.47** | **2.7%** | `light` |
| RNNoise, newer big model | 1.82 | 2.51 | 8.5% | three times the CPU, hardly better |
| [DPDFNet](https://github.com/ceva-ip/DPDFNet) 2, 16 kHz | 2.07 | 2.77 | 38% | |
| **Both together** | **2.16** | **2.94** | see below | `balanced` |
| **DPDFNet 2, 8 kHz** | **2.25** | **3.07** | **35%** | `full` |

- FastEnhancer L was not rated: it needs 79% of a core.
- DPDFNet 8, 8 kHz, was no better than DPDFNet 2 and needs twice the CPU.
- DPDFNet spends most of its time on many small steps. Simplifying its graph (492 to 474 steps) gave
  no real gain.
- RNNoise is small because it works on 32 frequency bands instead of every frequency.

### A call with pauses

In a real call a person speaks about half of the time. Here the caller speaks 45% of the time, with
noise at 10 dB:

| Filter | PESQ | Noise in the pauses | Large model runs |
|---|---|---|---|
| None | 1.89 | | |
| `light` | 2.83 | 38.5 dB lower | 0% |
| RNNoise, big model | 2.86 | 39.6 dB lower | 0% |
| `balanced` | 3.16 | 46.2 dB lower | 42–48% |
| `full` | 3.38 | 42.0 dB lower | 100% |

### CPU, memory and cost

One call between two phones, both filtered, on a cloud server with one core (1 vCPU):

| | CPU | Memory | |
|---|---|---|---|
| No filter | 12% | 36 MB (idle) | measured |
| `light` | about 16% | | calculated |
| `balanced` | about 50% | | calculated, each person speaks 45% of the time |
| `full` | about 80% (77–88%) | 86–90 MB | measured |

The calculated rows add the measured CPU of the models on that server to the measured call: 2.0% per
caller for the small model, and 34% (3.4 ms for each 10 ms) for the large one.

For a server at $7 a month, 1000 hours of such calls take CPU worth about $1.2 without the filter,
$1.5 with `light`, $4.8 with `balanced` and $7.7 with `full`. Network traffic does not depend on the
filter.

### Room reverb

DPDFNet was trained with reverberant speech, so it already lowers reverb. `SIP_DEREVERB=true` adds a
step before the models: weighted prediction error (WPE), which learns how the room repeats the voice
and subtracts it. It uses no model file.

3 LibriSpeech speakers in 6 rooms, with impulse responses recorded in real rooms (MIT survey),
through G.711 µ-law. PESQ against the dry voice:

| Setting | Reverb only | Reverb and noise (15 dB) | Speech without reverb |
|---|---|---|---|
| No filter | 2.49 | 2.16 | 4.28 |
| `light` | 2.25 | 2.23 | 3.82 |
| `light` and `SIP_DEREVERB` | 2.32 | 2.29 | 3.68 |
| `full` | 2.63 | 2.59 | 4.27 |
| `full` and `SIP_DEREVERB` | **2.83** | **2.73** | 4.16 |
| Reverb removal alone (not offered) | 2.64 | 2.23 | 4.16 |

- `balanced` was not measured here.
- `light` is worse than no filter for a caller with reverb and no noise, and it costs some quality on
  a voice that is already clean.
- The WPE filter looks back over 10 steps. With 6 the first column of the last row was 2.60, with 16
  it was 2.67, for more CPU. A second step that lowered what was left of the reverb made it worse.

It learns the room while the caller talks. It lowers reverb; it does not make a bathroom sound like a
studio. Moving closer to the microphone still helps more.

### In the build

The tests run on every build, on a clip with added noise. From one run on a laptop:

| | `light` | `balanced` | `full` |
|---|---|---|---|
| Voice to noise, from 9.9 dB | 12.5 dB | 17.7 dB | 17.8 dB |
| Time for 10 ms of audio, caller speaking | 0.18 ms | 3.1 ms | 3.4 ms |
| Delay of the filter | 24 ms | 50 ms | 50 ms |

Reverb removal takes 0.05 ms for 10 ms of audio.

## Limits

- It adds delay: about 30 ms in `light`, about 55 ms in `balanced` and `full`, and 10 ms more with
  `SIP_DEREVERB`.
- `balanced` and `full` cost a noticeable share of a CPU core per caller. `SIP_DENOISE_MAX_CALLS`
  keeps it in bounds.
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
