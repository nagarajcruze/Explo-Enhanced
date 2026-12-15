FROM --platform=$BUILDPLATFORM node:20-alpine AS ui-builder
ARG VERSION=dev
WORKDIR /app/src/web/frontend
COPY src/web/frontend/package*.json ./
RUN npm ci
COPY src/web/frontend/ ./
RUN VITE_VERSION=${VERSION} npm run build

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder

# Set the working directory
WORKDIR /app

# Copy the Go source code into the container
COPY ./ .

# Copy the built React frontend into the embed path
COPY --from=ui-builder /app/src/web/dist ./src/web/dist

# Build the Go binary based on the target architecture
ARG TARGETARCH
ARG VERSION=dev
RUN GOOS=linux GOARCH=$TARGETARCH go build -ldflags "-X explo/src/config.Version=${VERSION}" -o explo ./src/main/

FROM python:3.12-alpine

# Install runtime deps: libc compat, ffmpeg, chromaprint (fpcalc, for lossless upgrades), nodejs (for yt-dlp: without
# a JavaScript runtime YouTube refuses about 1 download in 13 with a 403), tzdata, shadow for user management, su-exec for user switching
RUN apk add --no-cache \
    libc6-compat \
    ffmpeg \
    chromaprint \
    nodejs \
    tzdata \
    shadow \
    su-exec

# Install ytmusicapi in the container
RUN pip install --no-cache-dir ytmusicapi yt-dlp

# yt-dlp uses Node (its default, Deno, is not in Alpine for arm/v7) and fetches the solver scripts matching its version
RUN printf '%s\n' '--js-runtimes node' '--remote-components ejs:github' > /etc/yt-dlp.conf

# Create user to set PUID/PGID values
RUN useradd -ms /bin/sh explo

# Set working directory
WORKDIR /opt/explo/

# Copy entrypoint, binary, python helper
COPY ./docker/start.sh /start.sh
COPY --from=builder /app/explo .
COPY src/downloader/youtube_music/search_ytmusic.py src/downloader/youtube_music/ytmusic_playlist.py ./


RUN chmod +x /start.sh ./explo


ENV WEB_ADDR=":7288"

EXPOSE 7288

CMD ["/start.sh"]
