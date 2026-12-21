//go:build windows
// +build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// runConnection handles a single connection lifecycle to the simulator.
// Returns nil when the simulator disconnects (allowing reconnection),
// or an error if cancelled via context.
func runConnection(ctx context.Context) error {
	// Initialize client with context
	client := simconnect.NewClient("GO Example - SimConnect Read facilities and their data",
		engine.WithContext(ctx),
	)

	// Retry connection until simulator is running
	fmt.Println("⏳ Waiting for simulator to start...")
	for {
		select {
		case <-ctx.Done():
			fmt.Println("🛑 Cancelled while waiting for simulator")
			return ctx.Err()
		default:
			if err := client.Connect(); err != nil {
				fmt.Printf("🔄 Connection attempt failed: %v, retrying in 2 seconds...\n", err)
				time.Sleep(2 * time.Second)
				continue
			}
			goto connected
		}
	}

connected:
	fmt.Println("✅ Connected to SimConnect, listening for messages...")
	// We can already register data definitions and requests here

	client.RequestFacilitiesListEX1(2000, types.SIMCONNECT_FACILITY_LIST_AIRPORT)

	// Wait for SIMCONNECT_RECV_ID_OPEN message to confirm connection is ready
	stream := client.Stream()
	// Main message processing loop
	for {
		select {
		case <-ctx.Done():
			fmt.Println("🔌 Context cancelled, disconnecting...")
			if err := client.Disconnect(); err != nil {
				fmt.Fprintf(os.Stderr, "❌ Disconnect error: %v\n", err)
			}
			//fmt.Println("Disconnected from SimConnect")
			return ctx.Err()
		case msg, ok := <-stream:
			if !ok {
				fmt.Println("📴 Stream closed (simulator disconnected)")
				return nil // Return nil to allow reconnection
			}

			if msg.Err != nil {
				fmt.Fprintf(os.Stderr, "❌ Error: %v\n", msg.Err)
				continue
			}

			fmt.Println("📨 Message received - ", types.SIMCONNECT_RECV_ID(msg.SIMCONNECT_RECV.DwID))

			//fmt.Printf("📨 Message received - ID: %d, Size: %d bytes\n", msg, msg.Size)

			// Handle specific messages
			// This could be done based on type and also if needed request IDs
			switch types.SIMCONNECT_RECV_ID(msg.DwID) {
			case types.SIMCONNECT_RECV_ID_OPEN:
				fmt.Println("🟢 Connection ready (SIMCONNECT_RECV_ID_OPEN received)")
				msg := msg.AsOpen()
				fmt.Println("📡 Received SIMCONNECT_RECV_OPEN message!")
				fmt.Printf("  Application Name: '%s'\n", engine.BytesToString(msg.SzApplicationName[:]))
				fmt.Printf("  Application Version: %d.%d\n", msg.DwApplicationVersionMajor, msg.DwApplicationVersionMinor)
				fmt.Printf("  Application Build: %d.%d\n", msg.DwApplicationBuildMajor, msg.DwApplicationBuildMinor)
				fmt.Printf("  SimConnect Version: %d.%d\n", msg.DwSimConnectVersionMajor, msg.DwSimConnectVersionMinor)
				fmt.Printf("  SimConnect Build: %d.%d\n", msg.DwSimConnectBuildMajor, msg.DwSimConnectBuildMinor)

			case types.SIMCONNECT_RECV_ID_AIRPORT_LIST:
				list := msg.AsAirportList()

				fmt.Printf("🏢 Received facility list:\n")
				fmt.Printf("  📋 Request ID: %d\n", list.DwRequestID)
				fmt.Printf("  📊 Array Size: %d\n", list.DwArraySize)
				fmt.Printf("  📦 Packet: %d of %d\n", list.DwEntryNumber, list.DwOutOf)

				if list.DwArraySize == 0 {
					fmt.Println("  No airports in this message")
					continue
				}

				// Calculate actual entry size from the message
				headerSize := unsafe.Sizeof(types.SIMCONNECT_RECV_FACILITIES_LIST{})
				actualDataSize := uintptr(msg.DwSize) - headerSize
				actualEntrySize := actualDataSize / uintptr(list.DwArraySize)

				fmt.Printf("  📏 Header size: %d bytes\n", headerSize)
				fmt.Printf("  📏 Entry stride: %d bytes (from SimConnect)\n", actualEntrySize)

				// Derive field offsets based on actual entry size reported by SimConnect.
				// MSFS 2020: char Ident[6] + char Region[3] = 9 bytes before doubles.
				// MSFS 2024: char Ident[9] + char Region[3] = 12 bytes before doubles.
				// Stride 41 = 36 data bytes + 5 trailing bytes (not prefix padding).
				var latOff, lonOff, altOff uintptr
				switch actualEntrySize {
				case 33: // MSFS 2020: ident[6] + region[3] + 3x float64 = 33
					latOff, lonOff, altOff = 9, 17, 25
				case 36, 40, 41: // MSFS 2024: ident[9] + region[3] + 3x float64 = 36 (+trailing bytes)
					latOff, lonOff, altOff = 12, 20, 28
				default:
					fmt.Fprintf(os.Stderr, "  ⚠️  Unrecognized entry size %d bytes — skipping batch\n", actualEntrySize)
					continue
				}

				fmt.Printf("  📏 Field offsets: lat=%d, lon=%d, alt=%d\n", latOff, lonOff, altOff)

				// dataStart points to the beginning of the array data (after the header)
				dataStart := unsafe.Pointer(uintptr(unsafe.Pointer(list)) + headerSize)

				for i := uint32(0); i < uint32(list.DwArraySize); i++ {
					entryPtr := unsafe.Pointer(uintptr(dataStart) + uintptr(i)*actualEntrySize)

					// Read fields at runtime-derived offsets
					// Ident and Region end where the doubles start: Ident[6] and Region at
					// 6 on MSFS 2020, Ident[9] and Region at 9 on MSFS 2024.
					var ident [9]byte
					var region [3]byte
					copy(ident[:], (*[9]byte)(entryPtr)[:latOff-3])
					copy(region[:], (*[3]byte)(unsafe.Pointer(uintptr(entryPtr) + latOff - 3))[:])

					lat := *(*float64)(unsafe.Pointer(uintptr(entryPtr) + latOff))
					lon := *(*float64)(unsafe.Pointer(uintptr(entryPtr) + lonOff))
					alt := *(*float64)(unsafe.Pointer(uintptr(entryPtr) + altOff))

					fmt.Printf("  ✈️  Airport #%d: %s (%s) | 🌍 Lat: %.6f, Lon: %.6f | 📏 Alt: %.2fm\n",
						i+1,
						engine.BytesToString(ident[:]),
						engine.BytesToString(region[:]),
						lat, lon, alt,
					)
				}

			default:
				// Other message types can be handled here
			}
		}
	}
}

func main() {
	// Create cancellable context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())

	// Setup signal handler for Ctrl+C
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt)
	go func() {
		<-sigChan
		fmt.Println("🛑 Received interrupt signal, shutting down...")
		cancel()
	}()

	fmt.Println("ℹ️  (Press Ctrl+C to exit)")

	// Reconnection loop - keeps trying to connect when simulator disconnects
	for {
		err := runConnection(ctx)
		if err != nil {
			// Context cancelled (Ctrl+C) - exit completely
			fmt.Printf("⚠️  Connection ended: %v\n", err)
			return
		}

		// Simulator disconnected (err == nil) - wait and retry
		fmt.Println("⏳ Waiting 5 seconds before reconnecting...")
		select {
		case <-ctx.Done():
			fmt.Println("🛑 Shutdown requested, not reconnecting")
			return
		case <-time.After(5 * time.Second):
			fmt.Println("🔄 Attempting to reconnect...")
		}
	}
}
