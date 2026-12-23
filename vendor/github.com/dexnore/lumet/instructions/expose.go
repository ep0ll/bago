package instructions

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/pkg/errors"
)

// Expose marks one or more container ports (e.g. "80", "8080/tcp", "8000-8010/udp",
// "127.0.0.1:80:8080/tcp") as exposed in the OCI image configuration (Dockerfile EXPOSE).
func Expose(ports ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		if len(ports) == 0 {
			return nil
		}
		var expanded []string
		for _, p := range ports {
			words, err := s.ExpandWords(ctx, p)
			if err != nil {
				return err
			}
			expanded = append(expanded, words...)
		}

		parsed, err := parseExposePorts(expanded)
		if err != nil {
			return err
		}

		if s.Image.Config.ExposedPorts == nil {
			s.Image.Config.ExposedPorts = make(map[string]struct{}, len(parsed))
		}
		for _, p := range parsed {
			s.Image.Config.ExposedPorts[p] = struct{}{}
		}
		s.CommitHistory(fmt.Sprintf("EXPOSE %s", strings.Join(parsed, " ")), false)
		return nil
	})
}

func parseExposePorts(ports []string) ([]string, error) {
	var out []string
	for _, raw := range ports {
		parsed, err := parseExposePort(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed...)
	}
	return out, nil
}

func parseExposePort(rawPort string) ([]string, error) {
	ip, hostPort, containerPort := splitExposeParts(rawPort)
	proto, containerPort, err := splitProtoPort(containerPort)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid port: %q", rawPort)
	}

	if ip != "" && ip[0] == '[' {
		rawIP, _, err := net.SplitHostPort(ip + ":")
		if err != nil {
			return nil, errors.Wrapf(err, "invalid IP address %v", ip)
		}
		ip = rawIP
	}
	if ip != "" && net.ParseIP(ip) == nil {
		return nil, errors.New("invalid IP address: " + ip)
	}

	startPort, endPort, err := parsePortRange(containerPort)
	if err != nil {
		return nil, errors.New("invalid containerPort: " + containerPort)
	}

	if hostPort != "" {
		startHostPort, endHostPort, err := parsePortRange(hostPort)
		if err != nil {
			return nil, errors.New("invalid hostPort: " + hostPort)
		}
		if (endPort - startPort) != (endHostPort - startHostPort) {
			if endPort != startPort {
				return nil, errors.Errorf("invalid ranges specified for container and host Ports: %s and %s", containerPort, hostPort)
			}
		}
	}

	count := endPort - startPort + 1
	ports := make([]string, 0, count)
	lowerProto := strings.ToLower(proto)
	for i := range count {
		ports = append(ports, strconv.Itoa(startPort+i)+"/"+lowerProto)
	}
	return ports, nil
}

func splitProtoPort(rawPort string) (proto string, port string, _ error) {
	port, proto, _ = strings.Cut(rawPort, "/")
	if port == "" {
		return "", "", errors.New("no port specified")
	}
	switch strings.ToLower(proto) {
	case "":
		return "tcp", port, nil
	case "tcp", "udp", "sctp":
		return proto, port, nil
	default:
		return "", "", errors.New("invalid proto: " + proto)
	}
}

func splitExposeParts(rawport string) (hostIP, hostPort, containerPort string) {
	parts := strings.Split(rawport, ":")
	switch len(parts) {
	case 1:
		return "", "", parts[0]
	case 2:
		return "", parts[0], parts[1]
	case 3:
		return parts[0], parts[1], parts[2]
	default:
		n := len(parts)
		return strings.Join(parts[:n-2], ":"), parts[n-2], parts[n-1]
	}
}

func parsePortRange(ports string) (startPort, endPort int, _ error) {
	if ports == "" {
		return 0, 0, errors.New("empty string specified for ports")
	}
	start, end, ok := strings.Cut(ports, "-")
	startPort, err := parsePortNumber(start)
	if err != nil {
		return 0, 0, errors.Wrapf(err, "invalid start port '%s'", start)
	}
	if !ok || start == end {
		return startPort, startPort, nil
	}
	endPort, err = parsePortNumber(end)
	if err != nil {
		return 0, 0, errors.Wrapf(err, "invalid end port '%s'", end)
	}
	if endPort < startPort {
		return 0, 0, errors.New("invalid port range: " + ports)
	}
	return startPort, endPort, nil
}

func parsePortNumber(rawPort string) (int, error) {
	if rawPort == "" {
		return 0, errors.New("value is empty")
	}
	port, err := strconv.ParseInt(rawPort, 10, 0)
	if err != nil {
		var numErr *strconv.NumError
		if errors.As(err, &numErr) {
			err = numErr.Err
		}
		return 0, err
	}
	if port < 0 || port > 65535 {
		return 0, errors.New("value out of range (0–65535)")
	}
	return int(port), nil
}
