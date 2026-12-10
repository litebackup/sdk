# frozen_string_literal: true

require "socket"
require "tmpdir"
require "uri"
require "json"

# A fake litebackup daemon on a unix socket, for the contract fixtures and
# unit tests: HTTP/1.1 with keep-alive and Content-Length bodies, enough for
# the SDK. It answers the connect probe itself and passes every other
# request to the reply callable, which returns [status, content type, body], or
# [status, content type, body, headers] with more response headers.
class ContractDaemon
  # One request the daemon received.
  Received = Data.define(:http_method, :path, :query, :body, :headers) do
    def json
      body.empty? ? nil : JSON.parse(body)
    end
  end

  STATUS_BODY = '{"session":"contract","server":"http://example","client_version":"2.0.0",' \
                '"lease_id":"s","watch":"inotify","databases":[]}'

  attr_reader :socket_path, :received, :sdk_versions, :directory

  # The header a reply names its daemon version in.
  VERSION_HEADER = "Litebackup-Client-Version"

  # Sets the version every answer but the connect probe's carries; nil sends none.
  def later_version=(version)
    @later_version_set = true
    @later_version = version
  end

  def initialize(client_version: "2.0.0", &reply)
    @reply = reply
    @client_version = client_version
    @directory = Dir.mktmpdir("lbr-")
    @socket_path = File.join(@directory, "client.sock")
    @received = []
    @probes = 0
    @sdk_versions = []
    @lock = Mutex.new
    @connections = []
    @stopped = true
    serve
  end

  def stopped?
    @stopped
  end

  # Listens on the socket and answers there until stop.
  def serve
    @stopped = false
    @server = UNIXServer.new(@socket_path)
    @acceptor = Thread.new { accept_connections(@server) }
  end

  # Closes the socket and every connection, as a daemon that exits does;
  # calls then fail with connection_failed until serve.
  def stop
    return if @stopped

    @stopped = true
    @server.close
    @acceptor.join
    @lock.synchronize { @connections.dup }.each do |connection|
      connection.shutdown(Socket::SHUT_RDWR)
    rescue IOError, SystemCallError
      nil
    end
    FileUtils.rm_f(@socket_path)
  end

  def close
    stop
    FileUtils.rm_rf(@directory)
  end

  # How many requests the daemon received, connect probes included.
  def request_count
    @lock.synchronize { @received.size + @probes }
  end

  # The requests other than the connect probe, as their method, path, and query.
  def requests
    @lock.synchronize { @received.dup }
  end

  private

  def accept_connections(server)
    loop do
      connection = server.accept
      @lock.synchronize { @connections << connection }
      Thread.new { answer_connection(connection) }
    end
  rescue IOError, SystemCallError
    nil
  end

  def answer_connection(connection)
    loop do
      request = read_request(connection)
      break if request.nil? || @stopped

      status, content_type, body, extra_headers = answer(request)
      # The daemon stopped while this request waited: it gets no answer.
      break if @stopped

      version = probe?(request) || !@later_version_set ? @client_version : @later_version
      extra_headers = (extra_headers || {}).dup
      # A reply may name its own daemon version, nil for none.
      version = extra_headers.delete(VERSION_HEADER) if extra_headers.key?(VERSION_HEADER)
      head = ["HTTP/1.1 #{status} Answer"]
      head << "#{VERSION_HEADER}: #{version}" unless version.nil?
      extra_headers.each { |name, value| head << "#{name}: #{value}" }
      head << "Content-Type: #{content_type}" << "Content-Length: #{body.bytesize}"
      connection.write("#{head.join("\r\n")}\r\n\r\n", body)
    end
  rescue IOError, SystemCallError
    nil
  ensure
    @lock.synchronize { @connections.delete(connection) }
    connection.close
  end

  def probe?(request)
    request.http_method == "GET" && request.path == "/v1/status/get" && request.query == { "limit" => "1" }
  end

  def answer(request)
    @lock.synchronize { @sdk_versions << request.headers["litebackup-sdk-version"].to_s }
    if probe?(request)
      @lock.synchronize { @probes += 1 }
      return [200, "application/json", STATUS_BODY]
    end

    @lock.synchronize { @received << request }
    @reply.call(request)
  end

  def read_request(connection)
    request_line = connection.gets("\r\n")
    return nil if request_line.nil?

    http_method, target = request_line.split(" ", 3)
    headers = {}
    while (line = connection.gets("\r\n")) && line != "\r\n"
      name, value = line.split(":", 2)
      headers[name.strip.downcase] = value.strip
    end
    body = connection.read(headers.fetch("content-length", "0").to_i).to_s
    path, query = target.split("?", 2)
    Received.new(http_method: http_method, path: path, query: URI.decode_www_form(query.to_s).to_h,
                 body: body, headers: headers)
  end
end
