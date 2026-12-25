// Programs to start from. Plain data, so the tests can run each one on a board.
export default [
  { name: 'Blink a light', when: 'always', command: 'while true; do keyhole pin 17 on; sleep 1; keyhole pin 17 off; sleep 1; done', note: 'For an LED and a resistor between GPIO 17 and ground.' },
  { name: 'Button for a light', when: 'pin', pin: 27, edge: 'low', command: 'if [ "$(keyhole pin 17)" = 1 ]; then keyhole pin 17 off; else keyhole pin 17 on; fi', note: 'A push button between GPIO 27 and ground switches what is on GPIO 17.' },
  { name: 'Doorbell', when: 'pin', pin: 22, edge: 'low', command: 'keyhole notify "Someone is at the door"', note: 'A push button between GPIO 22 and ground. Set up notifications on the System page first.' },
  { name: 'Light off at night', when: 'times', at: '23:00', command: 'keyhole pin 17 off' },
  { name: 'Wake my computer', when: 'times', at: '08:00', days: [1, 2, 3, 4, 5], command: 'keyhole wake Desk', note: 'Add a computer called Desk on the Network page first.' },
  { name: 'Chart the internet delay', when: 'times', every: 5, command: 'keyhole log "Internet delay" "$(ping -c 3 -q 1.1.1.1 | awk -F/ \'/avg/ {print $4}\')" ms', note: 'The chart is on the Sensors page.' },
  { name: 'Power button', when: 'pin', pin: 3, edge: 'low', admin: true, command: 'poweroff', note: 'A push button between GPIO 3 and ground. On this pin, pressing it again turns the board back on. I2C sensors use the same pin, so you can have one or the other.' },
];
