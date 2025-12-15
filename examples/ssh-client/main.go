package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/rs/zerolog"
	"golang.org/x/crypto/ssh"

	"github.com/cloudflare/cloudflared/carrier"
)

const hostname = "my-test-name"

func main() {
	// Set up a logger
	log := zerolog.New(os.Stderr).With().Timestamp().Logger()

	// Load private key from SSH_KEY_PATH env var
	keyPath := os.Getenv("SSH_KEY_PATH")
	if keyPath == "" {
		log.Fatal().Msg("SSH_KEY_PATH environment variable is required")
	}

	keyBytes, err := os.ReadFile(keyPath)
	if err != nil {
		log.Fatal().Err(err).Str("path", keyPath).Msg("Failed to read private key")
	}

	signer, err := ssh.ParsePrivateKey(keyBytes)
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to parse private key")
	}

	// SSH config using private key auth
	sshConfig := &ssh.ClientConfig{
		User: os.Getenv("SSH_USER"), // Set via env var or hardcode
		Auth: []ssh.AuthMethod{
			ssh.PublicKeys(signer),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // For MVP only - don't use in production
		Timeout:         30 * time.Second,
	}

	// Get command from args or use default
	command := "whoami"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}

	// Connect and run command
	output, err := runCommandViaAccess(hostname, command, sshConfig, &log)
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to run command")
	}

	fmt.Println("Output:")
	fmt.Println(output)
}

// runCommandViaAccess connects via Cloudflare Access and runs a command
func runCommandViaAccess(hostname, command string, sshConfig *ssh.ClientConfig, log *zerolog.Logger) (string, error) {
	// Create a pipe - one end for carrier, one for SSH client
	clientConn, carrierConn := net.Pipe()

	// Set up carrier options
	options := &carrier.StartOptions{
		OriginURL: "https://" + hostname,
		Headers:   make(http.Header),
		Host:      hostname,
	}
	options.Headers.Set("User-Agent", "ssh-client-mvp/1.0")

	// Create the WebSocket connection handler
	wsConn := carrier.NewWSConnection(log)

	// Start carrier in background - this bridges to Cloudflare edge
	errCh := make(chan error, 1)
	go func() {
		err := carrier.StartClient(wsConn, carrierConn, options)
		carrierConn.Close()
		errCh <- err
	}()

	// Establish SSH connection over the carrier pipe
	c, chans, reqs, err := ssh.NewClientConn(clientConn, hostname, sshConfig)
	if err != nil {
		clientConn.Close()
		return "", fmt.Errorf("SSH connection failed: %w", err)
	}

	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()

	// Create session and run command
	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("failed to create session: %w", err)
	}
	defer session.Close()

	// Run the command and capture output
	output, err := session.CombinedOutput(command)
	if err != nil {
		return string(output), fmt.Errorf("command failed: %w", err)
	}

	return string(output), nil
}
